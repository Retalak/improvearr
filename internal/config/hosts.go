package config

import (
	"fmt"
	"net"
	"strings"
)

// server.allowed_hosts guards against DNS rebinding: a web page on another
// site that points its own host name at improvearr's address, so the
// browser treats improvearr as that site and lets the page read it. Such
// requests carry the page's host name in their Host header, which isn't one
// of improvearr's.
//
// IP addresses and localhost are always allowed: a page can't be served
// from those names unless it is on improvearr's own network or machine.

// NormalizeAllowedHosts checks the server.allowed_hosts entries and returns
// them lowercased, without a trailing dot or duplicates. An entry is a host
// name (improvearr.example.com) or a wildcard for the names below one
// (*.example.com).
func NormalizeAllowedHosts(hosts []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, h := range hosts {
		n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
		name := strings.TrimPrefix(n, "*.")
		switch {
		case n == "":
			continue
		case strings.Contains(n, "://") || strings.ContainsAny(n, "/?#@ "):
			return nil, fmt.Errorf("server.allowed_hosts %q: give the host name only, such as improvearr.example.com", h)
		case strings.Contains(name, "*"):
			return nil, fmt.Errorf("server.allowed_hosts %q: a wildcard can only be a leading *., as in *.example.com", h)
		case strings.Contains(n, ":") && net.ParseIP(strings.Trim(n, "[]")) == nil:
			return nil, fmt.Errorf("server.allowed_hosts %q: leave out the port", h)
		case name == "":
			return nil, fmt.Errorf("server.allowed_hosts %q: not a host name", h)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out, nil
}

// HostAllowed reports whether a request whose Host header is hostport may
// be served, given the normalized server.allowed_hosts. Every host is
// allowed while the list is empty; otherwise IP addresses, localhost and
// the listed names are.
func HostAllowed(allowed []string, hostport string) bool {
	if len(allowed) == 0 {
		return true
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	for _, a := range allowed {
		if host == a {
			return true
		}
		if suffix, ok := strings.CutPrefix(a, "*"); ok && strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}
