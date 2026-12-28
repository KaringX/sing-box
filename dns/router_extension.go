// karing
package dns

import (
	"context"
	"errors"
	"net/netip"
	"strings"

	"github.com/sagernet/sing-box/adapter"
	C "github.com/sagernet/sing-box/constant"
	R "github.com/sagernet/sing-box/route/rule"
	E "github.com/sagernet/sing/common/exceptions"
	F "github.com/sagernet/sing/common/format"
	M "github.com/sagernet/sing/common/metadata"

	mDNS "github.com/miekg/dns"
)

type lookupCNAMEContextKey struct{}

type lookupCNAMEPath struct {
	name   string
	parent *lookupCNAMEPath
}

func (r *Router) lookupHostCNAME(ctx context.Context, domain string, response *mDNS.Msg, options adapter.DNSQueryOptions, allowFakeIP bool) ([]netip.Addr, bool, error) {
	if response == nil || response.Rcode != mDNS.RcodeSuccess {
		return nil, false, nil
	}
	name := mDNS.CanonicalName(domain)
	var target string
	for _, answer := range response.Answer {
		if cname, ok := answer.(*mDNS.CNAME); ok && mDNS.CanonicalName(cname.Hdr.Name) == name {
			target = mDNS.CanonicalName(cname.Target)
			break
		}
	}
	if target == "" {
		return nil, false, nil
	}
	path, _ := ctx.Value(lookupCNAMEContextKey{}).(*lookupCNAMEPath)
	depth := 0
	for entry := path; entry != nil; entry = entry.parent {
		depth++
		if entry.name == target {
			return nil, true, E.New("CNAME loop detected for ", domain)
		}
	}
	if target == name {
		return nil, true, E.New("CNAME loop detected for ", domain)
	}
	if depth >= 16 {
		return nil, true, E.New("CNAME chain too deep for ", domain)
	}
	ctx = context.WithValue(ctx, lookupCNAMEContextKey{}, &lookupCNAMEPath{name: name, parent: path})
	options.Transport = nil
	if allowFakeIP {
		_, addresses, err := r.LookupTag(ctx, target, options)
		return addresses, true, err
	}
	addresses, err := r.Lookup(ctx, target, options)
	return addresses, true, err
}

func (r *Router) lookupTransport(ctx context.Context, transport adapter.DNSTransport, domain string, options adapter.DNSQueryOptions, responseCheck func(*mDNS.Msg) bool, allowFakeIP bool) ([]netip.Addr, error) {
	addresses, err := r.client.Lookup(ctx, transport, domain, options, responseCheck)
	if err != nil || len(addresses) != 0 || transport == nil || transport.Type() != C.DNSTypeHosts {
		return addresses, err
	}
	qType := uint16(mDNS.TypeA)
	if r.resolveLookupStrategy(options) == C.DomainStrategyIPv6Only {
		qType = mDNS.TypeAAAA
	}
	request := new(mDNS.Msg)
	request.SetQuestion(mDNS.Fqdn(domain), qType)
	response, err := r.client.Exchange(ctx, transport, request, r.finalizeExchangeOptions(options), responseCheck)
	if err != nil {
		return nil, err
	}
	if addresses, followed, err := r.lookupHostCNAME(ctx, domain, response, options, allowFakeIP); followed {
		return addresses, err
	}
	return addresses, nil
}

func (r *Router) LookupTag(ctx context.Context, domain string, options adapter.DNSQueryOptions) (string, []netip.Addr, error) {
	if r.transport == nil { //karing
		return "", nil, E.New("router closed") //karing
	}
	r.rulesAccess.RLock()
	if r.closing {
		r.rulesAccess.RUnlock()
		return "", nil, E.New("dns router closed") //karing
	}
	rules := r.rules
	legacyDNSMode := r.legacyDNSMode
	r.rulesAccess.RUnlock()
	var (
		transportTag  string //karing
		responseAddrs []netip.Addr
		err           error
	)
	printResult := func() {
		if err == nil && len(responseAddrs) == 0 {
			err = E.New("empty result")
		}
		if err != nil {
			if errors.Is(err, ErrResponseRejectedCached) {
				r.logger.DebugContext(ctx, "response rejected for ", domain, " (cached)")
			} else if errors.Is(err, ErrResponseRejected) {
				r.logger.DebugContext(ctx, "response rejected for ", domain)
			} else if R.IsRejected(err) {
				r.logger.DebugContext(ctx, "lookup rejected for ", domain)
			} else if errors.Is(err, ErrNotCached) {
				r.logger.DebugContext(ctx, "cache-only lookup missed for ", domain)
			} else {
				r.logger.ErrorContext(ctx, E.Cause(err, "lookup failed for ", domain))
			}
		}
		if err != nil {
			err = E.Cause(err, "lookup ", domain)
		}
	}
	r.logger.DebugContext(ctx, "lookup domain ", domain)
	ctx, metadata := adapter.ExtendContext(ctx)
	metadata.Destination = M.Socksaddr{}
	metadata.Domain = FqdnToDomain(domain)
	metadata.DNSResponse = nil
	metadata.NamedDNSResponses = nil
	metadata.DestinationAddressMatchFromResponse = false
	if options.Transport != nil {
		transport := options.Transport
		transportTag = transport.Tag() //karing
		if options.Strategy == C.DomainStrategyAsIS {
			options.Strategy = r.defaultDomainStrategy
		}
		responseAddrs, err = r.lookupTransport(ctx, transport, domain, options, nil, true)
	} else if !legacyDNSMode {
		transportTag, responseAddrs, err = r.lookupWithRules(ctx, rules, domain, options, true) //karing
	} else {
		var (
			transport adapter.DNSTransport
			rule      adapter.DNSRule
			ruleIndex int
		)
		ruleIndex = -1
		for {
			dnsCtx := adapter.OverrideContext(ctx)
			dnsOptions := options
			transport, rule, ruleIndex = r.matchDNS(ctx, rules, false, ruleIndex, true, &dnsOptions)
			if rule != nil {
				switch action := rule.Action().(type) {
				case *R.RuleActionReject:
					return "", nil, &R.RejectedError{Cause: action.Error(ctx)}
				case *R.RuleActionPredefined:
					responseAddrs = nil
					if action.Rcode != mDNS.RcodeSuccess {
						err = RcodeError(action.Rcode)
					} else {
						err = nil
						for _, answer := range action.Answer {
							switch record := answer.(type) {
							case *mDNS.A:
								responseAddrs = append(responseAddrs, M.AddrFromIP(record.A))
							case *mDNS.AAAA:
								responseAddrs = append(responseAddrs, M.AddrFromIP(record.AAAA))
							}
						}
					}
					goto response
				}
			}
			if transport != nil { //karing
				transportTag = transport.Tag()
			} else { //karing
				transportTag = ""
			}
			responseCheck := addressLimitResponseCheck(rule, metadata)
			if dnsOptions.Strategy == C.DomainStrategyAsIS {
				dnsOptions.Strategy = r.defaultDomainStrategy
			}
			responseAddrs, err = r.lookupTransport(dnsCtx, transport, domain, dnsOptions, responseCheck, true)
			if responseCheck == nil || err == nil {
				break
			}
			printResult()
		}
	}
response:
	printResult()
	if len(responseAddrs) > 0 {
		laterString := F.MakeLaterString(func() (s string) { //karing
			// As16 avoids dereferencing a possibly corrupted zone handle
			parts := make([]string, 0, len(responseAddrs))
			for _, addr := range responseAddrs {
				parts = append(parts, netip.AddrFrom16(addr.As16()).Unmap().String())
			}
			return strings.Join(parts, " ")
		})
		r.logger.InfoContext(ctx, "lookup succeed for ", domain, ": ", laterString) //karing
	}
	return transportTag, responseAddrs, err
}
