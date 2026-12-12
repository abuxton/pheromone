package config

import (
	"fmt"
	"net/netip"
	"strings"
)

// ParseTrustedProxies converts ui.trusted_proxies entries (bare IP addresses or
// CIDR prefixes) into prefixes. A bare address becomes a single-host prefix.
// It returns an error naming every invalid entry.
func ParseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0, len(entries))
	var bad []string
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if strings.Contains(e, "/") {
			pfx, err := netip.ParsePrefix(e)
			if err != nil {
				bad = append(bad, e)
				continue
			}
			prefixes = append(prefixes, pfx.Masked())
			continue
		}
		addr, err := netip.ParseAddr(e)
		if err != nil {
			bad = append(bad, e)
			continue
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	if len(bad) > 0 {
		return prefixes, fmt.Errorf("invalid trusted proxy entries (want IP or CIDR): %s", strings.Join(bad, ", "))
	}
	return prefixes, nil
}
