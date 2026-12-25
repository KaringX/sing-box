package hosts

import (
	"context"
	"net/netip"
	"os"

	"github.com/sagernet/sing-box/adapter"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/dns"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	E "github.com/sagernet/sing/common/exceptions"
	"github.com/sagernet/sing/service"
	"github.com/sagernet/sing/service/filemanager"

	mDNS "github.com/miekg/dns"
)

func RegisterTransport(registry *dns.TransportRegistry) {
	dns.RegisterTransport[option.HostsDNSServerOptions](registry, C.DNSTypeHosts, NewTransport)
}

var (
	_ adapter.DNSTransport                    = (*Transport)(nil)
	_ adapter.DNSTransportWithPreferredDomain = (*Transport)(nil)
)

type Transport struct {
	dns.TransportAdapter
	ctx        context.Context //karing
	files      []*File
	predefined map[string][]netip.Addr
	cnames     map[string]string //karing
}

func NewTransport(ctx context.Context, logger log.ContextLogger, tag string, options option.HostsDNSServerOptions) (adapter.DNSTransport, error) {
	var (
		files      []*File
		predefined = make(map[string][]netip.Addr)
		cnames     = make(map[string]string) //karing
	)
	if len(options.Path) == 0 {
		defaultFile, err := NewDefault()
		if err != nil {
			return nil, err
		}
		files = append(files, defaultFile)
	} else {
		for _, path := range options.Path {
			files = append(files, NewFile(ctx, filemanager.BasePath(ctx, os.ExpandEnv(path))))
		}
	}
	if options.Predefined != nil {
		for _, entry := range options.Predefined.Entries() {
			predefined[mDNS.CanonicalName(entry.Key)] = entry.Value
		}
	}
	if options.CName != nil { //karing
		for _, entry := range options.CName.Entries() {
			cnames[mDNS.CanonicalName(entry.Key)] = mDNS.CanonicalName(entry.Value)
		}
	}
	return &Transport{
		TransportAdapter: dns.NewTransportAdapter(C.DNSTypeHosts, tag, nil),
		ctx:              ctx, //karing
		files:            files,
		predefined:       predefined,
		cnames:           cnames, //karing
	}, nil
}

func (t *Transport) Start(stage adapter.StartStage, scope *adapter.Scope) error {
	return nil
}

func (t *Transport) Reset() {
}

func (t *Transport) PreferredDomain(domain string) bool {
	if _, loaded := t.cnames[domain]; loaded { //karing
		return true
	}
	if _, loaded := t.predefined[domain]; loaded {
		return true
	}
	for _, file := range t.files {
		if len(file.Lookup(domain)) > 0 {
			return true
		}
	}
	return false
}

func (t *Transport) Exchange(ctx context.Context, message *mDNS.Msg) (*mDNS.Msg, error) {
	question := message.Question[0]
	domain := mDNS.CanonicalName(question.Name)
	if question.Qtype == mDNS.TypeA || question.Qtype == mDNS.TypeAAAA {
		cnameTarget, cnameFound, err := t.resolveCName(domain) //karing
		if err != nil {                                        //karing
			return nil, err
		}
		if cnameFound { //karing
			domain = cnameTarget
		}
		if addresses, ok := t.predefined[domain]; ok {
			return dns.FixedResponse(message.Id, question, addresses, C.DefaultDNSTTL), nil
		}
		for _, file := range t.files {
			addresses := file.Lookup(domain)
			if len(addresses) > 0 {
				return dns.FixedResponse(message.Id, question, addresses, C.DefaultDNSTTL), nil
			}
		}
		if cnameFound { //karing
			dnsRouter := service.FromContext[adapter.DNSRouter](t.ctx)
			if dnsRouter == nil {
				return nil, E.New("DNS router not found")
			}
			addresses, err := dnsRouter.Lookup(ctx, mDNS.CanonicalName(domain), adapter.DNSQueryOptions{})
			if err != nil {
				return nil, err
			}
			if len(addresses) > 0 {
				return dns.FixedResponse(message.Id, question, addresses, C.DefaultDNSTTL), nil
			}
		}
	}
	return &mDNS.Msg{
		MsgHdr: mDNS.MsgHdr{
			Id:       message.Id,
			Rcode:    mDNS.RcodeNameError,
			Response: true,
		},
		Question: []mDNS.Question{question},
	}, nil
}

func (t *Transport) ExchangeAsync(ctx context.Context, message *mDNS.Msg, callback func(response *mDNS.Msg, err error)) {
	callback(t.Exchange(ctx, message))
}
