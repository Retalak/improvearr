package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
)

// Another site can't post the setup form to turn the login off (or set its
// own), nor post the other forms.
func TestCrossSiteFormsRefused(t *testing.T) {
	s, h := newAuthServer(t, "")
	skip := url.Values{"action": {"skip"}, "ack": {"on"}, "next": {"/"}}
	for name, hdr := range map[string][2]string{
		"Sec-Fetch-Site": {"Sec-Fetch-Site", "cross-site"},
		"Origin":         {"Origin", "https://evil.example"},
	} {
		req := httptest.NewRequest("POST", "/setup", strings.NewReader(skip.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set(hdr[0], hdr[1])
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || s.login.Mode() != auth.Unset {
			t.Errorf("cross-site setup (%s) = %d, login %s; want 403 and unset", name, rec.Code, s.login.Mode())
		}
	}
	// The same form from improvearr's own page works.
	req := httptest.NewRequest("POST", "/setup", strings.NewReader(skip.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || s.login.Mode() != auth.Disabled {
		t.Errorf("same-origin setup = %d, login %s", rec.Code, s.login.Mode())
	}
}

// Signing out ends the session on the server: a copy of the cookie no
// longer works.
func TestLogoutEndsSession(t *testing.T) {
	_, h := newLoginServer(t, "")
	c := sessionFrom(t, postLogin(h, "/login", "admin", "secret12", "/"))
	other := sessionFrom(t, postLogin(h, "/login", "admin", "secret12", "/"))
	if rec := getWith(h, "/", c); rec.Code != 200 {
		t.Fatalf("signed in = %d", rec.Code)
	}
	req := httptest.NewRequest("POST", "/logout", nil)
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("logout = %d", rec.Code)
	}
	if rec := getWith(h, "/", c); rec.Code != 401 {
		t.Errorf("signed-out cookie = %d, want 401", rec.Code)
	}
	if rec := getWith(h, "/", other); rec.Code != 200 {
		t.Errorf("another browser's session = %d, want 200", rec.Code)
	}
}

// Sessions are kept in the database: they survive a restart.
func TestSessionsSurviveRestart(t *testing.T) {
	s, _ := newLoginServer(t, "")
	st := memStore{}
	m, _ := auth.Load(context.Background(), st)
	if err := m.Set(context.Background(), "admin", "secret12"); err != nil {
		t.Fatal(err)
	}
	s.SetLogin(m)
	h := s.Handler()
	c := sessionFrom(t, postLogin(h, "/login", "admin", "secret12", "/"))
	m2, err := auth.Load(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	s.SetLogin(m2)
	if rec := getWith(s.Handler(), "/", c); rec.Code != 200 {
		t.Errorf("session after restart = %d, want 200", rec.Code)
	}
}

func TestLoginAttemptsLimited(t *testing.T) {
	_, h := newLoginServer(t, "")
	for i := range loginMaxFailures {
		if rec := postLogin(h, "/login", "admin", "guess"+string(rune('a'+i)), "/"); rec.Code != 401 {
			t.Fatalf("guess %d = %d", i, rec.Code)
		}
	}
	rec := postLogin(h, "/login", "admin", "secret12", "/")
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "Too many failed sign-ins") {
		t.Fatalf("after %d failures = %d %q", loginMaxFailures, rec.Code, rec.Body.String())
	}
	// Basic auth on the API counts the same failures.
	req := httptest.NewRequest("GET", "/api/v1/status", nil)
	req.SetBasicAuth("admin", "secret12")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("API basic auth after failures = %d", rec.Code)
	}
}

// The same wrong credentials sent over and over (a reverse proxy forwarding
// its own basic auth) are one failure, not many: they don't lock out the
// login form.
func TestRepeatedWrongBasicAuthIsOneFailure(t *testing.T) {
	_, h := newLoginServer(t, "")
	for range loginMaxFailures * 3 {
		req := httptest.NewRequest("GET", "/", nil)
		req.SetBasicAuth("proxy", "proxypass")
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	if rec := postLogin(h, "/login", "admin", "secret12", "/"); rec.Code != http.StatusSeeOther {
		t.Errorf("login after repeated proxy credentials = %d, want 303", rec.Code)
	}
}

// With server.allowed_hosts set, other host names (DNS rebinding) are
// refused; IP addresses and localhost always work.
func TestAllowedHosts(t *testing.T) {
	s, _ := newLoginServer(t, "")
	cfg := *s.cfg.Load()
	cfg.Server.AllowedHosts = []string{"improvearr.example.com", "improvearr"}
	s.SetConfig(&cfg)
	h := s.Handler()
	for host, want := range map[string]int{
		"improvearr.example.com": 200,
		"improvearr:7979":        200,
		"192.168.1.5:7979":       200,
		"localhost:7979":         200,
		"rebind.evil.example":    http.StatusMisdirectedRequest,
	} {
		req := httptest.NewRequest("GET", "/api/v1/settings/login", nil)
		req.Host = host
		req.Header.Set("X-Api-Key", "key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q = %d, want %d", host, rec.Code, want)
		}
	}
	// The UI page, with the API key in it, is refused too.
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "rebind.evil.example"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest || strings.Contains(rec.Body.String(), "apiKey") {
		t.Errorf("UI on a foreign host = %d %q", rec.Code, rec.Body.String())
	}
}

// The Settings page can't save allowed hosts that would lock it out.
func TestSaveAllowedHostsKeepsThisPage(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, fstest.MapFS{}, log, "dev")
	s.SetSettings(fakeSettings{})
	h := s.Handler()
	for hosts, want := range map[string]int{
		`["other.example"]`:                   400,
		`["improvearr.example.com", "other"]`: 200,
		`[]`:                                  200,
	} {
		body := `{"version":"v1","config":{"server":{"allowed_hosts":` + hosts + `}}}`
		req := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(body))
		req.Host = "improvearr.example.com:443"
		req.Header.Set("X-Api-Key", "key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("allowed_hosts %s = %d %s, want %d", hosts, rec.Code, rec.Body.String(), want)
		}
	}
}

// Release submissions are capped at maxReleaseBody: a real one, with a long
// magnet link, fits; anything over is refused with 413.
func TestReleaseBodyLimit(t *testing.T) {
	h := newTestServer(t)
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + strings.Repeat("&tr=udp%3A%2F%2Ftracker.example.org%3A1337%2Fannounce", 150)
	if len(magnet) < 7<<10 {
		t.Fatalf("magnet is only %d bytes", len(magnet))
	}
	for path, body := range map[string]string{
		"/api/v1/releases":                 `{"title":"x","magnetUrl":"%s","instance":"nope"}`,
		"/api/v1/webhook/autobrr":          `{"release_name":"x","magnet":"%s","instance":"nope"}`,
		"/compat/nope/api/v3/release/push": `{"title":"x","magnetUrl":"%s"}`,
	} {
		for _, c := range []struct {
			value string
			want  int
		}{
			{magnet, 400}, // fits; refused only for the unknown instance
			{strings.Repeat("a", maxReleaseBody), http.StatusRequestEntityTooLarge},
		} {
			req := httptest.NewRequest("POST", path, strings.NewReader(fmt.Sprintf(body, c.value)))
			req.Header.Set("X-Api-Key", "key")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("POST %s with %d bytes = %d %s, want %d", path, len(c.value), rec.Code, rec.Body.String(), c.want)
			}
		}
	}
}
