package hosts

import (
	E "github.com/sagernet/sing/common/exceptions"

	mDNS "github.com/miekg/dns"
)

func (t *Transport) resolveCName(domain string) (string, bool, error) {
	domain = mDNS.CanonicalName(domain)
	visited := make(map[string]struct{})
	target := domain
	found := false
	for i := 0; i < 16; i++ {
		if _, loaded := visited[target]; loaded {
			return "", false, E.New("CNAME loop detected for ", domain)
		}
		visited[target] = struct{}{}
		cname, loaded := t.cnames[target]
		if !loaded {
			return target, found, nil
		}
		found = true
		target = mDNS.CanonicalName(cname)
	}
	return "", false, E.New("CNAME chain too deep for ", domain)
}
