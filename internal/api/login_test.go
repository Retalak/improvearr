package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
)

// memStore is an in-memory auth.Store.
type memStore map[string]string

func (m memStore) GetString(_ context.Context, k string) (string, bool, error) {
	v, ok := m[k]
	return v, ok, nil
}

func (m memStore) SetString(_ context.Context, k, v string) error {
	m[k] = v
	return nil
}

// newAuthServer is a server with an empty login database: the login is not set up.
func newAuthServer(t *testing.T, base string) (*Server, http.Handler) {
	t.Helper()
	auth.HashCost = bcrypt.MinCost
	m, err := auth.Load(context.Background(), memStore{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	cfg.Server.URLBase = base
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ui := fstest.MapFS{
		"index.html": {Data: []byte(`<html><head></head></html>`)},
		"logo.svg":   {Data: []byte("<svg/>")},
	}
	s := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, ui, log, "1.2.3")
	s.SetLogin(m)
	return s, s.Handler()
}

// newLoginServer is a server with the login admin / secret.
func newLoginServer(t *testing.T, base string) (*Server, http.Handler) {
	t.Helper()
	s, h := newAuthServer(t, base)
	if err := s.login.Set(context.Background(), "admin", "secret12"); err != nil {
		t.Fatal(err)
	}
	return s, h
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

// Proton Pass ignores a form that is a child of <body> and makes up most of
// the page (see writeAuthPage), so the form must sit in a wrapper. The fields
// keep the autocomplete tokens password managers use to recognise a login.
func TestLoginFormWorksWithPasswordManagers(t *testing.T) {
	_, h := newLoginServer(t, "")
	body := getWith(h, "/").Body.String()
	for _, want := range []string{"<body><main>\n<form ", "</form>\n</main></body>", `autocomplete="username"`, `autocomplete="current-password"`} {
		if !strings.Contains(body, want) {
			t.Errorf("login page lacks %q: %q", want, body)
		}
	}
	if strings.Contains(body, "autofocus") {
		t.Errorf("login page uses autofocus: %q", body)
	}
}

func TestLoginSetsSessionCookie(t *testing.T) {
	_, h := newLoginServer(t, "")
	if rec := postLogin(h, "/login", "admin", "wrong", "/"); rec.Code != 401 || len(rec.Result().Cookies()) != 0 ||
		!strings.Contains(rec.Body.String(), "Wrong username or password") {
		t.Fatalf("bad password = %d %v", rec.Code, rec.Result().Cookies())
	}

	rec := postLogin(h, "/login", "admin", "secret12", "/logs?x=1")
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
	if rec := getWith(h, "/api/v1/settings/apikey", c); rec.Code != 401 {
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
	for _, next := range []string{"https://evil.example/", "//evil.example/", `/\evil.example`, "x",
		"/\t/other.example", "/\n/other.example", "/\r/other.example", "/\x7f/other.example", `/a\b`} {
		if rec := postLogin(h, "/login", "admin", "secret12", next); rec.Header().Get("Location") != "/" {
			t.Errorf("next %q redirected to %q", next, rec.Header().Get("Location"))
		}
	}
}

func TestSessionEndsWhenCredentialsChange(t *testing.T) {
	s, h := newLoginServer(t, "")
	c := sessionFrom(t, postLogin(h, "/login", "admin", "secret12", "/"))
	if err := s.login.Set(context.Background(), "admin", "changed1"); err != nil {
		t.Fatal(err)
	}
	if rec := getWith(h, "/", c); rec.Code != 401 {
		t.Errorf("session after password change = %d, want 401", rec.Code)
	}
	c = sessionFrom(t, postLogin(h, "/login", "admin", "changed1", "/"))
	cfg := *s.cfg.Load()
	cfg.Server.APIKey = "other"
	s.SetConfig(&cfg)
	if rec := getWith(h, "/", c); rec.Code != 401 {
		t.Errorf("session after API key change = %d, want 401", rec.Code)
	}
}

func TestSessionExpires(t *testing.T) {
	s, _ := newLoginServer(t, "")
	srv := s.cfg.Load().Server
	req := httptest.NewRequest("GET", "/", nil)
	id, err := s.login.NewSession(context.Background(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: newSession(srv, s.login.Secret(), id, time.Now().Add(-time.Minute))})
	if s.sessionOK(req) {
		t.Error("expired session accepted")
	}
}

func TestLoginUnderURLBase(t *testing.T) {
	_, h := newLoginServer(t, "/improvearr")
	if rec := getWith(h, "/improvearr/"); rec.Code != 401 || !strings.Contains(rec.Body.String(), `action="/improvearr/login"`) {
		t.Fatalf("login form under base = %d %q", rec.Code, rec.Body.String())
	}
	rec := postLogin(h, "/improvearr/login", "admin", "secret12", "/logs")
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
	req.SetBasicAuth("admin", "secret12")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("GET / with basic auth = %d", rec.Code)
	}
}
