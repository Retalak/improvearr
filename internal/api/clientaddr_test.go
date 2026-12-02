package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Retalak/improvearr/internal/config"
)

func TestClientAddr(t *testing.T) {
	s, _ := newAuthServer(t, "")
	cfg := *s.cfg.Load()
	cfg.Server.TrustedProxies = []string{"172.16.0.0/12", "::1/128"}
	s.cfg.Store(&cfg)

	for _, c := range []struct {
		name, remote, xff, realIP, want string
	}{
		{"direct, no header", "203.0.113.7:5555", "", "", "203.0.113.7"},
		{"untrusted peer: header ignored", "203.0.113.7:5555", "198.51.100.1", "", "203.0.113.7"},
		{"untrusted peer: X-Real-IP ignored", "203.0.113.7:5555", "", "198.51.100.1", "203.0.113.7"},
		{"trusted proxy", "172.18.0.2:5555", "198.51.100.1", "", "198.51.100.1"},
		{"trusted proxy, no header", "172.18.0.2:5555", "", "", "172.18.0.2"},
		{"client-sent entries ignored", "172.18.0.2:5555", "1.1.1.1, 198.51.100.1", "", "198.51.100.1"},
		{"chain of trusted proxies", "172.18.0.2:5555", "198.51.100.1, 172.20.0.9, 172.19.0.3", "", "198.51.100.1"},
		{"all hops trusted", "172.18.0.2:5555", "172.20.0.9", "", "172.20.0.9"},
		{"garbage hop stops the walk", "172.18.0.2:5555", "198.51.100.1, junk, 172.20.0.9", "", "172.20.0.9"},
		{"hop with port", "172.18.0.2:5555", "198.51.100.1:4444", "", "198.51.100.1"},
		{"IPv6 hop with port", "172.18.0.2:5555", "[2001:db8::5]:4444", "", "2001:db8::5"},
		{"mapped IPv4 peer", "[::ffff:172.18.0.2]:5555", "::ffff:198.51.100.1", "", "198.51.100.1"},
		{"IPv6 proxy", "[::1]:5555", "2001:db8::5", "", "2001:db8::5"},
		{"X-Real-IP from trusted proxy", "172.18.0.2:5555", "", "198.51.100.1", "198.51.100.1"},
		{"X-Forwarded-For wins over X-Real-IP", "172.18.0.2:5555", "198.51.100.1", "1.1.1.1", "198.51.100.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.realIP != "" {
			r.Header.Set("X-Real-IP", c.realIP)
		}
		if got := s.clientAddr(r); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}

	// Several header lines are one list, in order.
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.2:5555"
	r.Header.Add("X-Forwarded-For", "1.1.1.1")
	r.Header.Add("X-Forwarded-For", "198.51.100.1, 172.20.0.9")
	if got := s.clientAddr(r); got != "198.51.100.1" {
		t.Errorf("multiple header lines: got %s", got)
	}
	if got := s.clientAddrs(r); got != "198.51.100.1 via 172.18.0.2" {
		t.Errorf("clientAddrs: got %q", got)
	}
}

// Behind a trusted proxy, failed sign-ins are counted per real client, so
// one client guessing doesn't lock out everyone else behind the proxy.
func TestLoginLimitPerForwardedClient(t *testing.T) {
	s, h := newLoginServer(t, "")
	cfg := *s.cfg.Load()
	cfg.Server.TrustedProxies, _ = config.NormalizeTrustedProxies([]string{"172.16.0.0/12"})
	s.cfg.Store(&cfg)

	post := func(remote, xff, pass string) int {
		form := url.Values{"username": {"admin"}, "password": {pass}, "next": {"/"}}
		req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = remote
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range loginMaxFailures {
		// A different wrong password each time, so each counts as a guess.
		post("172.18.0.2:1", "198.51.100.1", "wrong"+string(rune('a'+i)))
	}
	if code := post("172.18.0.2:1", "198.51.100.1", "secret12"); code != http.StatusTooManyRequests {
		t.Errorf("guessing client: got %d, want 429", code)
	}
	// Spoofing a different address to the left doesn't escape the limit.
	if code := post("172.18.0.2:1", "9.9.9.9, 198.51.100.1", "secret12"); code != http.StatusTooManyRequests {
		t.Errorf("spoofing client: got %d, want 429", code)
	}
	if code := post("172.18.0.2:1", "198.51.100.2", "secret12"); code != http.StatusSeeOther {
		t.Errorf("other client behind the proxy: got %d, want 303", code)
	}
}
