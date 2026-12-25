// karing
package hosts

import (
	E "github.com/sagernet/sing/common/exceptions"

	mDNS "github.com/miekg/dns"
)

func resolveCName(domain string, cnames map[string]string) (string, error) {
	domain = mDNS.CanonicalName(domain)
	visited := make(map[string]struct{})
	target := domain
	for i := 0; i < 16; i++ {
		if _, loaded := visited[target]; loaded {
			return "", E.New("CNAME loop detected for ", domain)
		}
		visited[target] = struct{}{}
		cname, loaded := cnames[target]
		if !loaded {
			return target, nil
		}
		target = cname
	}
	return "", E.New("CNAME chain too deep for ", domain)
}
