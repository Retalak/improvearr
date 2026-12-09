package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDescribe(t *testing.T) {
	for _, tc := range []struct {
		version, dist, channel, install string
		enabled                         bool
	}{
		{"edge-abc1234", "docker", Edge, Docker, true},
		{"0.3.0", "docker", Stable, Docker, true},
		{"0.3.0", "binary", Stable, Binary, true},
		{"0.4.0-rc.1", "binary", Prerelease, Binary, true},
		{"0.3.0-4-gabc1234", "", Dev, Source, false},
		{"0.3.0-4-gabc1234-dirty", "", Dev, Source, false},
		{"0.3.0-dirty", "", Dev, Source, false},
		{"0.3.1-next", "binary", Dev, Binary, false},
		{"dev", "", Dev, Source, false},
		{"abc1234", "", Dev, Source, false},
	} {
		in := Describe(tc.version, tc.dist)
		if in.Channel != tc.channel || in.Install != tc.install || in.Enabled != tc.enabled {
			t.Errorf("Describe(%q, %q) = %s/%s/%t, want %s/%s/%t", tc.version, tc.dist,
				in.Channel, in.Install, in.Enabled, tc.channel, tc.install, tc.enabled)
		}
	}
}

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"0.3.0", "0.3.0", 0},
		{"v0.3.0", "0.3.0", 0},
		{"0.3.1", "0.3.0", 1},
		{"0.10.0", "0.9.9", 1},
		{"1.0.0", "0.99.99", 1},
		{"0.4.0-rc.1", "0.4.0", -1},
		{"0.4.0-rc.2", "0.4.0-rc.1", 1},
		{"0.4.0-rc.10", "0.4.0-rc.9", 1},
		{"0.4.0-beta", "0.4.0-alpha", 1},
		{"0.4.0-rc.1", "0.4.0-rc", 1},
		{"0.4.0-rc.1", "0.3.9", 1},
		{"junk", "0.1.0", -1},
	} {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func fakeGitHub(t *testing.T, routes map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckStable(t *testing.T) {
	gh := fakeGitHub(t, map[string]string{
		"/repos/" + Repo + "/releases/latest": `{"tag_name":"v0.4.0","html_url":"https://example/r/v0.4.0"}`,
	})
	c := NewChecker("0.3.0", "binary", true, nil)
	c.API = gh.URL
	c.Check(context.Background())
	in := c.Info()
	if !in.Available || in.Latest != "0.4.0" || in.URL != "https://example/r/v0.4.0" || in.Error != "" || in.Checked.IsZero() {
		t.Fatalf("got %+v", in)
	}

	c = NewChecker("0.4.0", "docker", true, nil)
	c.API = gh.URL
	c.Check(context.Background())
	if in := c.Info(); in.Available || in.Latest != "0.4.0" {
		t.Fatalf("up to date: got %+v", in)
	}
}

func TestCheckPrerelease(t *testing.T) {
	gh := fakeGitHub(t, map[string]string{
		"/repos/" + Repo + "/releases": `[
			{"tag_name":"v0.5.0-rc.3","draft":true},
			{"tag_name":"v0.5.0-rc.2","html_url":"rc2","prerelease":true},
			{"tag_name":"v0.4.0","html_url":"r040"},
			{"tag_name":"v0.5.0-rc.1","html_url":"rc1","prerelease":true}
		]`,
	})
	c := NewChecker("0.5.0-rc.1", "docker", true, nil)
	c.API = gh.URL
	c.Check(context.Background())
	if in := c.Info(); !in.Available || in.Latest != "0.5.0-rc.2" || in.URL != "rc2" {
		t.Fatalf("got %+v", in)
	}
}

func TestCheckEdge(t *testing.T) {
	gh := fakeGitHub(t, map[string]string{
		"/repos/" + Repo + "/compare/abc1234...main": `{"status":"behind","ahead_by":3,"html_url":"cmp"}`,
		"/repos/" + Repo + "/commits/main":           `{"sha":"def5678900000000"}`,
	})
	c := NewChecker("edge-abc1234", "docker", true, nil)
	c.API = gh.URL
	c.Check(context.Background())
	if in := c.Info(); !in.Available || in.Behind != 3 || in.Latest != "edge-def5678" || in.URL != "cmp" {
		t.Fatalf("got %+v", in)
	}
}

func TestCheckErrorKeepsLastResult(t *testing.T) {
	gh := fakeGitHub(t, map[string]string{
		"/repos/" + Repo + "/releases/latest": `{"tag_name":"v0.4.0","html_url":"r"}`,
	})
	c := NewChecker("0.3.0", "binary", true, nil)
	c.API = gh.URL
	c.Check(context.Background())
	gh.Close()
	c.Check(context.Background())
	if in := c.Info(); !in.Available || in.Latest != "0.4.0" || in.Error == "" {
		t.Fatalf("got %+v", in)
	}
}

func TestDisabled(t *testing.T) {
	c := NewChecker("0.3.0", "binary", false, nil)
	c.API = "http://127.0.0.1:1" // never called
	c.Check(context.Background())
	if in := c.Info(); in.Enabled || in.Error != "" || !in.Checked.IsZero() {
		t.Fatalf("got %+v", in)
	}
}
