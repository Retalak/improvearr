package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Retalak/improvearr/internal/auth"
)

func postForm(h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSetupPageUntilLoginChosen(t *testing.T) {
	_, h := newAuthServer(t, "")
	for _, path := range []string{"/", "/logs", "/logo.svg"} {
		rec := getWith(h, path)
		body := rec.Body.String()
		if rec.Code != 401 || !strings.Contains(body, "Set up a login") || !strings.Contains(body, "Continue without a login") ||
			strings.Contains(body, "apiKey") || strings.Contains(body, "<svg/>") {
			t.Errorf("GET %s = %d %q, want only the setup page", path, rec.Code, body)
		}
	}
	// The API still needs the API key.
	if rec := getWith(h, "/api/v1/config"); rec.Code != 401 {
		t.Errorf("API without key = %d", rec.Code)
	}
	if rec := postLogin(h, "/login", "admin", "", "/"); rec.Code != 401 {
		t.Errorf("POST /login before setup = %d", rec.Code)
	}
}

func TestSetupCreatesLogin(t *testing.T) {
	s, h := newAuthServer(t, "")
	form := url.Values{"action": {"create"}, "username": {"me"}, "password": {"pw"}, "confirm": {"other"}, "next": {"/logs"}}
	if rec := postForm(h, "/setup", form); rec.Code != 401 || !strings.Contains(rec.Body.String(), "don&#39;t match") {
		t.Fatalf("mismatched passwords = %d %q", rec.Code, rec.Body.String())
	}
	form.Set("confirm", "pw")
	rec := postForm(h, "/setup", form)
	if rec.Code != 303 || rec.Header().Get("Location") != "/logs" {
		t.Fatalf("setup = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if s.login.Mode() != auth.Enabled || !s.login.Check("me", "pw") || s.login.Check("me", "px") || s.login.Check("Me", "pw") {
		t.Fatal("login not saved")
	}
	// Signed in straight away.
	if got := getWith(h, "/", sessionFrom(t, rec)); got.Code != 200 || !strings.Contains(got.Body.String(), "login:true") {
		t.Errorf("GET / after setup = %d", got.Code)
	}
	// The setup form can't replace a login once there is one.
	form.Set("username", "attacker")
	postForm(h, "/setup", form)
	if s.login.Check("attacker", "pw") {
		t.Error("setup form replaced an existing login")
	}
	if rec := getWith(h, "/"); !strings.Contains(rec.Body.String(), `action="/login"`) {
		t.Errorf("GET / without session after setup is not the login form: %q", rec.Body.String())
	}
}

func TestSetupWithoutLogin(t *testing.T) {
	s, h := newAuthServer(t, "")
	if rec := postForm(h, "/setup", url.Values{"action": {"skip"}}); rec.Code != 401 || s.login.Mode() != auth.Unset {
		t.Fatalf("skip without acknowledging = %d, mode %s", rec.Code, s.login.Mode())
	}
	if rec := postForm(h, "/setup", url.Values{"action": {"skip"}, "ack": {"on"}}); rec.Code != 303 || s.login.Mode() != auth.Disabled {
		t.Fatalf("skip = %d, mode %s", rec.Code, s.login.Mode())
	}
	if rec := getWith(h, "/"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "login:false") {
		t.Errorf("GET / without login = %d", rec.Code)
	}
}

func loginAPI(h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	req.Header.Set("X-Api-Key", "key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSettingsLoginAPI(t *testing.T) {
	s, h := newLoginServer(t, "")
	if rec := loginAPI(h, "GET", "/api/v1/settings/login", nil); !strings.Contains(rec.Body.String(), `"enabled"`) {
		t.Errorf("GET login = %q", rec.Body.String())
	}
	change := map[string]string{"current_username": "admin", "current_password": "wrong", "username": "new", "password": "pw2"}
	if rec := loginAPI(h, "PUT", "/api/v1/settings/login", change); rec.Code != 403 || s.login.Check("new", "pw2") {
		t.Fatalf("change with a wrong current password = %d", rec.Code)
	}
	change["current_password"] = "secret"
	change["password"] = ""
	if rec := loginAPI(h, "PUT", "/api/v1/settings/login", change); rec.Code != 400 {
		t.Fatalf("empty new password = %d", rec.Code)
	}
	change["password"] = "pw2"
	rec := loginAPI(h, "PUT", "/api/v1/settings/login", change)
	if rec.Code != 200 || !s.login.Check("new", "pw2") || s.login.Check("admin", "secret") {
		t.Fatalf("change = %d %q", rec.Code, rec.Body.String())
	}
	// The browser that made the change stays signed in.
	if got := getWith(h, "/", sessionFrom(t, rec)); got.Code != 200 {
		t.Errorf("GET / with the new session = %d", got.Code)
	}

	off := map[string]string{"current_username": "new", "current_password": "nope"}
	if rec := loginAPI(h, "POST", "/api/v1/settings/login/disable", off); rec.Code != 403 || s.login.Mode() != auth.Enabled {
		t.Fatalf("disable with a wrong password = %d", rec.Code)
	}
	off["current_password"] = "pw2"
	if rec := loginAPI(h, "POST", "/api/v1/settings/login/disable", off); rec.Code != 200 || s.login.Mode() != auth.Disabled {
		t.Fatalf("disable = %d", rec.Code)
	}
	// Setting one up again needs no current login.
	if rec := loginAPI(h, "PUT", "/api/v1/settings/login", map[string]string{"username": "a", "password": "b"}); rec.Code != 200 || !s.login.Check("a", "b") {
		t.Fatalf("set up again = %d", rec.Code)
	}
}

func TestBasicAuthUsesLogin(t *testing.T) {
	_, h := newLoginServer(t, "")
	for _, tc := range []struct {
		user, pass string
		want       int
	}{{"admin", "secret", 200}, {"admin", "secret", 200}, {"admin", "wrong", 401}, {"other", "secret", 401}} {
		req := httptest.NewRequest("GET", "/api/v1/config", nil)
		req.SetBasicAuth(tc.user, tc.pass)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("basic auth %s/%s = %d, want %d", tc.user, tc.pass, rec.Code, tc.want)
		}
	}
}
