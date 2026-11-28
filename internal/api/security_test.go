package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Retalak/improvearr/internal/auth"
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
