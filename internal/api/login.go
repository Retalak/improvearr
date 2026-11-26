package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/config"
)

// The UI signs in with a login form and a session cookie instead of HTTP
// basic auth. Browsers reuse basic auth credentials for every path below the
// one that asked for them, so with improvearr at the root of a site they
// were sent to every other app on it too (https://example.com/sonarr and so
// on), which then rejected them or prompted for their own. The cookie is
// read only by improvearr.

const (
	sessionCookie = "improvearr_session"
	sessionMaxAge = 30 * 24 * time.Hour
)

// sessionKey is the key session cookies are signed with. It covers the
// username, password (or its hash) and API key, so changing any of them
// signs everyone out.
func sessionKey(srv config.Server) []byte {
	h := sha256.New()
	for _, s := range []string{"improvearr session", srv.Username, srv.Password, srv.PasswordHash, srv.APIKey} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return h.Sum(nil)
}

func sessionMAC(srv config.Server, expires string) string {
	m := hmac.New(sha256.New, sessionKey(srv))
	m.Write([]byte(expires))
	return hex.EncodeToString(m.Sum(nil))
}

// newSession returns a session cookie value that is valid until expires.
func newSession(srv config.Server, expires time.Time) string {
	exp := strconv.FormatInt(expires.Unix(), 10)
	return exp + "." + sessionMAC(srv, exp)
}

// sessionOK reports whether r carries an unexpired session cookie signed
// for srv's current credentials.
func sessionOK(r *http.Request, srv config.Server) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	exp, mac, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	unix, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() >= unix {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(sessionMAC(srv, exp)))
}

// cookiePath scopes the session cookie to improvearr's own paths.
func cookiePath(srv config.Server) string { return srv.URLBase + "/" }

// secureRequest reports whether the browser reached improvearr over HTTPS,
// directly or through a reverse proxy.
func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// safeNext returns next if it is a path on this server, else "/". It stops
// the login form from redirecting to another site.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	srv := s.cfg.Load().Server
	next := safeNext(r.PostFormValue("next"))
	if srv.Username == "" {
		http.Redirect(w, r, srv.URLBase+next, http.StatusSeeOther)
		return
	}
	u, p := r.PostFormValue("username"), r.PostFormValue("password")
	if !credentialsOK(srv, u, p) {
		s.log.Warn("UI login failed", "username", u, "remote", r.RemoteAddr)
		s.loginPage(w, srv, next, "Wrong username or password.")
		return
	}
	expires := time.Now().Add(sessionMaxAge)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    newSession(srv, expires),
		Path:     cookiePath(srv),
		Expires:  expires,
		MaxAge:   int(sessionMaxAge / time.Second),
		HttpOnly: true,
		Secure:   secureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, srv.URLBase+next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	srv := s.cfg.Load().Server
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     cookiePath(srv),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, srv.URLBase+"/", http.StatusSeeOther)
}

// loginPage writes the sign-in form. It is self-contained (no scripts or
// assets), because nothing else is served until the user signs in. It is
// sent with 401 but no WWW-Authenticate header, so the browser shows the
// page rather than its own basic auth prompt.
func (s *Server) loginPage(w http.ResponseWriter, srv config.Server, next, msg string) {
	errHTML := ""
	if msg != "" {
		errHTML = `<p class="err" role="alert">` + html.EscapeString(msg) + `</p>`
	}
	page := `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>improvearr: sign in</title>
<style>
:root{color-scheme:dark;font-family:system-ui,-apple-system,'Segoe UI',Roboto,sans-serif;font-size:14px}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#1f1f23;color:#e6e6e6;padding:16px}
form{width:100%;max-width:320px;background:#2a2a30;border:1px solid #3a3a42;border-radius:6px;padding:24px;display:flex;flex-direction:column;gap:12px}
h1{margin:0 0 4px;font-size:20px}h1 span{color:#5d9cec}
label{display:flex;flex-direction:column;gap:4px;color:#9a9aa5}
input{font:inherit;color:#e6e6e6;background:#1f1f23;border:1px solid #3a3a42;border-radius:4px;padding:8px}
input:focus{outline:2px solid #5d9cec;outline-offset:-1px}
button{font:inherit;cursor:pointer;color:#fff;background:#5d9cec;border:0;border-radius:4px;padding:9px;margin-top:4px}
.err{margin:0;color:#f05050}
</style></head><body>
<form method="post" action="` + html.EscapeString(srv.URLBase+"/login") + `">
<h1>improve<span>arr</span></h1>` + errHTML + `
<label>Username<input name="username" autocomplete="username" required autofocus></label>
<label>Password<input name="password" type="password" autocomplete="current-password" required></label>
<input type="hidden" name="next" value="` + html.EscapeString(next) + `">
<button type="submit">Sign in</button>
</form></body></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(page))
}
