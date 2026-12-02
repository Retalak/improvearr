package config

import (
	"net/netip"
	"slices"
	"testing"
)

func TestNormalizeTrustedProxies(t *testing.T) {
	got, err := NormalizeTrustedProxies([]string{" 172.18.0.5 ", "172.16.5.0/12", "::1", "::ffff:10.0.0.0/104", "[fd00::1]", "172.18.0.5", ""})
	want := []string{"172.18.0.5/32", "172.16.0.0/12", "::1/128", "10.0.0.0/8", "fd00::1/128"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	for _, bad := range []string{"proxy", "10.0.0.0/33", "0.0.0.0/0", "::/0", "1.2.3.4:80", "fe80::1%eth0", "::ffff:0.0.0.0/64"} {
		if _, err := NormalizeTrustedProxies([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTrustedProxy(t *testing.T) {
	p := TrustedProxyPrefixes([]string{"172.16.0.0/12", "::1/128"})
	for addr, want := range map[string]bool{
		"172.18.0.5":        true,
		"::ffff:172.18.0.5": true,
		"::1":               true,
		"172.32.0.1":        false,
		"8.8.8.8":           false,
	} {
		if got := TrustedProxy(p, netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: got %v, want %v", addr, got, want)
		}
	}
	if TrustedProxy(nil, netip.MustParseAddr("127.0.0.1")) {
		t.Error("trusted with no proxies listed")
	}
}

func TestParseTrustedProxies(t *testing.T) {
	cfg, err := Parse([]byte("server:\n  trusted_proxies: [172.18.0.5, 10.0.0.0/8]\n"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"172.18.0.5/32", "10.0.0.0/8"}; !slices.Equal(cfg.Server.TrustedProxies, want) {
		t.Errorf("got %q, want %q", cfg.Server.TrustedProxies, want)
	}
	if _, err := Parse([]byte("server:\n  trusted_proxies: [0.0.0.0/0]\n"), "test"); err == nil {
		t.Error("0.0.0.0/0 accepted")
	}
}
