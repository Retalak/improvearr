package config

import (
	"slices"
	"testing"
)

func TestNormalizeAllowedHosts(t *testing.T) {
	got, err := NormalizeAllowedHosts([]string{" Improvearr.Example.com. ", "improvearr", "*.LAN", "improvearr", ""})
	if want := []string{"improvearr.example.com", "improvearr", "*.lan"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	for _, bad := range []string{"https://improvearr", "improvearr:7979", "improvearr/x", "a.*.com", "*.", "*"} {
		if _, err := NormalizeAllowedHosts([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestHostAllowed(t *testing.T) {
	allowed := []string{"improvearr.example.com", "improvearr", "*.lan"}
	for host, want := range map[string]bool{
		"improvearr.example.com":      true,
		"IMPROVEARR.example.com:443":  true,
		"improvearr.example.com.":     true,
		"improvearr:7979":             true,
		"box.lan":                     true,
		"a.b.lan:7979":                true,
		"lan":                         false,
		"evil.example":                false,
		"improvearr.example.com.evil": false,
		"evillan":                     false,
		"192.168.1.5:7979":            true,
		"[::1]:7979":                  true,
		"localhost:7979":              true,
		"":                            false,
	} {
		if got := HostAllowed(allowed, host); got != want {
			t.Errorf("HostAllowed(%q) = %t, want %t", host, got, want)
		}
	}
	if !HostAllowed(nil, "anything.example") {
		t.Error("an empty list refused a host")
	}
}
