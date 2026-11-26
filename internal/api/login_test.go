package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
)

func newLoginServer(t *testing.T, base string) (*Server, http.Handler) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	cfg.Server.URLBase = base
	cfg.Server.Username = "admin"
	cfg.Server.Password = "secret"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ui := fstest.MapFS{
		"index.html": {Data: []byte(`<html><head></head></html>`)},
		"logo.svg":   {Data: []byte("<svg/>")},
	}
	s := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, ui, log, "1.2.3")
	return s, s.Handler()
}

func postLogin(h http.Handler, path, user, pass, next string) *httptest.ResponseRecorder {
	form := url.Values{"username": {user}, "password": {pass}, "next": {next}}
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func getWith(h http.Handler, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sessionFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("no session cookie in %v", rec.Header())
	return nil
}

// The UI must never ask for basic auth: browsers would then send those
// credentials to every other app on the same site.
func TestUIShowsLoginFormNotBasicAuthPrompt(t *testing.T) {
	_, h := newLoginServer(t, "")
	for _, path := range []string{"/", "/some/page?x=1", "/logo.svg"} {
		rec := getWith(h, path)
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("GET %s = %d, WWW-Authenticate %q; want 401 without a challenge", path, rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
		body := rec.Body.String()
		if !strings.Contains(body, `action="/login"`) || strings.Contains(body, "apiKey") || strings.Contains(body, "<svg/>") {
			t.Errorf("GET %s did not serve only the login form: %q", path, body)
		}
	}
	if body := getWith(h, "/some/page?x=1").Body.String(); !strings.Contains(body, `name="next" value="/some/page?x=1"`) {
		t.Errorf("login form does not return to the requested page: %q", body)
	}
}

func TestLoginSetsSessionCookie(t *testing.T) {
	_, h := newLoginServer(t, "")
	if rec := postLogin(h, "/login", "admin", "wrong", "/"); rec.Code != 401 || len(rec.Result().Cookies()) != 0 ||
		!strings.Contains(rec.Body.String(), "Wrong username or password") {
		t.Fatalf("bad password = %d %v", rec.Code, rec.Result().Cookies())
	}

	rec := postLogin(h, "/login", "admin", "secret", "/logs?x=1")
	if rec.Code != 303 || rec.Header().Get("Location") != "/logs?x=1" {
		t.Fatalf("login = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	c := sessionFrom(t, rec)
	if c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie = %+v", c)
	}
	if rec := getWith(h, "/", c); rec.Code != 200 || !strings.Contains(rec.Body.String(), `apiKey:"key"`) ||
		!strings.Contains(rec.Body.String(), "login:true") {
		t.Errorf("GET / with session = %d %q", rec.Code, rec.Body.String())
	}
	if rec := getWith(h, "/logo.svg", c); rec.Code != 200 || rec.Body.String() != "<svg/>" {
		t.Errorf("asset with session = %d", rec.Code)
	}
	// The cookie doesn't stand in for the API key.
	if rec := getWith(h, "/api/v1/config", c); rec.Code != 401 {
		t.Errorf("API with only a session = %d, want 401", rec.Code)
	}

	tampered := *c
	tampered.Value = strings.Replace(c.Value, ".", "0.", 1)
	if rec := getWith(h, "/", &tampered); rec.Code != 401 {
		t.Errorf("tampered cookie = %d, want 401", rec.Code)
	}

	// Logging out clears the cookie.
	req := httptest.NewRequest("POST", "/logout", nil)
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != 303 || out.Header().Get("Location") != "/" || sessionFrom(t, out).MaxAge >= 0 {
		t.Errorf("logout = %d %q %v", out.Code, out.Header().Get("Location"), out.Result().Cookies())
	}
}

func TestLoginDoesNotRedirectOffSite(t *testing.T) {
	_, h := newLoginServer(t, "")
	for _, next := range []string{"https://evil.example/", "//evil.example/", `/\evil.example`, "x"} {
		if rec := postLogin(h, "/login", "admin", "secret", next); rec.Header().Get("Location") != "/" {
			t.Errorf("next %q redirected to %q", next, rec.Header().Get("Location"))
		}
	}
}

func TestSessionEndsWhenCredentialsChange(t *testing.T) {
	s, h := newLoginServer(t, "")
	c := sessionFrom(t, postLogin(h, "/login", "admin", "secret", "/"))
	cfg := *s.cfg.Load()
	cfg.Server.Password = "changed"
	s.SetConfig(&cfg)
	if rec := getWith(h, "/", c); rec.Code != 401 {
		t.Errorf("session after password change = %d, want 401", rec.Code)
	}
}

func TestSessionExpires(t *testing.T) {
	s, _ := newLoginServer(t, "")
	srv := s.cfg.Load().Server
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: newSession(srv, time.Now().Add(-time.Minute))})
	if sessionOK(req, srv) {
		t.Error("expired session accepted")
	}
}

func TestLoginUnderURLBase(t *testing.T) {
	_, h := newLoginServer(t, "/improvearr")
	if rec := getWith(h, "/improvearr/"); rec.Code != 401 || !strings.Contains(rec.Body.String(), `action="/improvearr/login"`) {
		t.Fatalf("login form under base = %d %q", rec.Code, rec.Body.String())
	}
	rec := postLogin(h, "/improvearr/login", "admin", "secret", "/logs")
	if rec.Code != 303 || rec.Header().Get("Location") != "/improvearr/logs" {
		t.Fatalf("login under base = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	c := sessionFrom(t, rec)
	if c.Path != "/improvearr/" {
		t.Errorf("cookie path = %q, want /improvearr/", c.Path)
	}
	if rec := getWith(h, "/improvearr/", c); rec.Code != 200 {
		t.Errorf("GET under base with session = %d", rec.Code)
	}
}

// A basic auth header sent unprompted (a reverse proxy, a script) still works.
func TestUIAcceptsUnpromptedBasicAuth(t *testing.T) {
	_, h := newLoginServer(t, "")
	req := httptest.NewRequest("GET", "/", nil)
	req.SetBasicAuth("admin", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("GET / with basic auth = %d", rec.Code)
	}
}

func TestLoginWithPasswordHash(t *testing.T) {
	s, h := newLoginServer(t, "")
	hash, err := config.HashPassword("hashed secret")
	if err != nil {
		t.Fatal(err)
	}
	cfg := *s.cfg.Load()
	cfg.Server.Password, cfg.Server.PasswordHash = "", hash
	s.SetConfig(&cfg)
	if rec := postLogin(h, "/login", "admin", "secret", "/"); rec.Code != 401 {
		t.Errorf("login with the old password = %d, want 401", rec.Code)
	}
	c := sessionFrom(t, postLogin(h, "/login", "admin", "hashed secret", "/"))
	if rec := getWith(h, "/", c); rec.Code != 200 {
		t.Errorf("UI with session = %d", rec.Code)
	}
	for range 2 { // the second request is answered from the cache of verified passwords
		req := httptest.NewRequest("GET", "/api/status", nil)
		req.SetBasicAuth("admin", "hashed secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == 401 {
			t.Errorf("API with basic auth = %d", rec.Code)
		}
	}
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.SetBasicAuth("admin", "wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("API with a wrong password = %d, want 401", rec.Code)
	}

	// A new hash (a changed password) ends the session.
	other, _ := config.HashPassword("hashed secret")
	cfg.Server.PasswordHash = other
	s.SetConfig(&cfg)
	if rec := getWith(h, "/", c); rec.Code != 401 {
		t.Errorf("session after the hash changed = %d, want 401", rec.Code)
	}
}
