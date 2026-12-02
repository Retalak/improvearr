package api

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Retalak/improvearr/internal/config"
)

// clientAddr is the address of the client that sent r, without a port: the
// one sign-in attempts are limited by and that log lines name.
//
// It is r's peer address, unless the peer is one of server.trusted_proxies:
// then X-Forwarded-For is read from the right, skipping trusted proxies,
// and the first other address is the client. Entries left of it were sent
// by the client (or by proxies it chose) and are ignored, so a client can't
// pick its own address. Without X-Forwarded-For, X-Real-IP is used.
func (s *Server) clientAddr(r *http.Request) string {
	peer, ok := peerAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	trusted := config.TrustedProxyPrefixes(s.cfg.Load().Server.TrustedProxies)
	if !config.TrustedProxy(trusted, peer) {
		return peer.String()
	}
	hops := forwardedFor(r.Header.Values("X-Forwarded-For"))
	if len(hops) == 0 {
		if a, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			return a.Unmap().WithZone("").String()
		}
		return peer.String()
	}
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := hopAddr(hops[i])
		if !ok {
			break // not an address: the last good hop is as far as we can trust
		}
		client = a
		if !config.TrustedProxy(trusted, a) {
			break
		}
	}
	return client.String()
}

// clientAddrs is the log value for r's client: its address, followed by
// " via " and the proxy's when the two differ.
func (s *Server) clientAddrs(r *http.Request) string {
	c := s.clientAddr(r)
	if p, ok := peerAddr(r.RemoteAddr); ok && p.String() != c {
		return c + " via " + p.String()
	}
	return c
}

// peerAddr parses a RemoteAddr ("ip:port", or a bare ip).
func peerAddr(remote string) (netip.Addr, bool) {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap().WithZone(""), true
}

// forwardedFor splits X-Forwarded-For header lines into their entries, in order.
func forwardedFor(values []string) []string {
	var out []string
	for _, v := range values {
		for _, e := range strings.Split(v, ",") {
			if e = strings.TrimSpace(e); e != "" {
				out = append(out, e)
			}
		}
	}
	return out
}

// hopAddr parses one X-Forwarded-For entry. Some proxies add a port
// ("1.2.3.4:5678", "[::1]:5678").
func hopAddr(e string) (netip.Addr, bool) {
	if a, err := netip.ParseAddr(e); err == nil {
		return a.Unmap().WithZone(""), true
	}
	if ap, err := netip.ParseAddrPort(e); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}
