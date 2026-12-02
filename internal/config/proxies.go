package config

import (
	"fmt"
	"net/netip"
	"strings"
)

// server.trusted_proxies lists the reverse proxies whose X-Forwarded-For
// and X-Real-IP headers improvearr believes, so that it sees (and rate
// limits sign-ins by) the real client address rather than the proxy's.
// Headers from any other address are ignored: a client talking to
// improvearr directly could otherwise claim to be anyone.

// NormalizeTrustedProxies checks the server.trusted_proxies entries and
// returns them in canonical form, without duplicates. An entry is an IP
// address (172.18.0.5) or a CIDR range (172.16.0.0/12, fd00::/8).
func NormalizeTrustedProxies(entries []string) ([]string, error) {
	prefixes, err := parseTrustedProxies(entries)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[netip.Prefix]bool{}
	for _, p := range prefixes {
		if !seen[p] {
			seen[p] = true
			out = append(out, p.String())
		}
	}
	return out, nil
}

// TrustedProxyPrefixes returns the address ranges of normalized
// server.trusted_proxies entries. Entries that don't parse are skipped.
func TrustedProxyPrefixes(entries []string) []netip.Prefix {
	var out []netip.Prefix
	for _, e := range entries {
		if p, err := parseTrustedProxy(e); err == nil && p.IsValid() {
			out = append(out, p)
		}
	}
	return out
}

func parseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, e := range entries {
		p, err := parseTrustedProxy(e)
		if err != nil {
			return nil, err
		}
		if p.IsValid() {
			out = append(out, p)
		}
	}
	return out, nil
}

// parseTrustedProxy parses one entry. An empty entry gives the zero Prefix.
func parseTrustedProxy(entry string) (netip.Prefix, error) {
	e := strings.TrimSpace(entry)
	if e == "" {
		return netip.Prefix{}, nil
	}
	var p netip.Prefix
	if strings.Contains(e, "/") {
		var err error
		if p, err = netip.ParsePrefix(e); err != nil {
			return netip.Prefix{}, fmt.Errorf("server.trusted_proxies %q: not an IP address or CIDR range, such as 172.16.0.0/12", entry)
		}
	} else {
		a, err := netip.ParseAddr(strings.Trim(e, "[]"))
		if err != nil || a.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("server.trusted_proxies %q: not an IP address or CIDR range, such as 172.16.0.0/12", entry)
		}
		a = a.Unmap()
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4In6() {
		// ::ffff:a.b.c.d/n: compare as the IPv4 range it names.
		if p.Bits() < 96 {
			return netip.Prefix{}, fmt.Errorf("server.trusted_proxies %q: give the IPv4 range instead", entry)
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	p = p.Masked()
	if p.Bits() == 0 {
		return netip.Prefix{}, fmt.Errorf("server.trusted_proxies %q: trusting every address would let any client choose the address improvearr sees; list your proxy's address or network", entry)
	}
	return p, nil
}

// TrustedProxy reports whether addr is in one of prefixes.
func TrustedProxy(prefixes []netip.Prefix, addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
