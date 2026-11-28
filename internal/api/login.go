package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"math"
	"net"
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
// login (secret, see auth.Manager.Secret) and the API key, so changing
// either signs everyone out.
func sessionKey(srv config.Server, secret string) []byte {
	h := sha256.New()
	for _, s := range []string{"improvearr session", secret, srv.APIKey} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return h.Sum(nil)
}

func sessionMAC(srv config.Server, secret, payload string) string {
	m := hmac.New(sha256.New, sessionKey(srv, secret))
	m.Write([]byte(payload))
	return hex.EncodeToString(m.Sum(nil))
}

// newSession returns the cookie value for session id, valid until expires:
// "<expires>.<id>.<mac>".
func newSession(srv config.Server, secret, id string, expires time.Time) string {
	payload := strconv.FormatInt(expires.Unix(), 10) + "." + id
	return payload + "." + sessionMAC(srv, secret, payload)
}

// sessionID returns the ID of the session r's cookie names, if the cookie is
// unexpired and signed for the current login. The session may have ended
// since: see auth.Manager.SessionValid.
func sessionID(r *http.Request, srv config.Server, secret string) (string, bool) {
	if secret == "" {
		return "", false
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false
	}
	i := strings.LastIndexByte(c.Value, '.')
	if i < 0 {
		return "", false
	}
	payload, mac := c.Value[:i], c.Value[i+1:]
	exp, id, ok := strings.Cut(payload, ".")
	if !ok || id == "" {
		return "", false
	}
	unix, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() >= unix {
		return "", false
	}
	if !hmac.Equal([]byte(mac), []byte(sessionMAC(srv, secret, payload))) {
		return "", false
	}
	return id, true
}

// sessionOK reports whether r carries the cookie of a session that is
// signed for the current login and has not ended.
func (s *Server) sessionOK(r *http.Request) bool {
	id, ok := sessionID(r, s.cfg.Load().Server, s.login.Secret())
	return ok && s.login.SessionValid(id)
}

// startSession signs the browser in with a new session for the current login.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request) error {
	srv := s.cfg.Load().Server
	expires := time.Now().Add(sessionMaxAge)
	id, err := s.login.NewSession(r.Context(), expires)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    newSession(srv, s.login.Secret(), id, expires),
		Path:     cookiePath(srv),
		Expires:  expires,
		MaxAge:   int(sessionMaxAge / time.Second),
		HttpOnly: true,
		Secure:   secureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	return nil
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

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	srv := s.cfg.Load().Server
	next := safeNext(r.PostFormValue("next"))
	if !s.loginEnabled() {
		http.Redirect(w, r, srv.URLBase+next, http.StatusSeeOther)
		return
	}
	u, p := r.PostFormValue("username"), r.PostFormValue("password")
	switch ok, wait := s.checkLogin(r, u, p); {
	case wait > 0:
		s.loginPageCode(w, http.StatusTooManyRequests, srv, next, tooManyMessage(wait))
		return
	case !ok:
		s.loginPage(w, srv, next, "Wrong username or password.")
		return
	}
	if err := s.startSession(w, r); err != nil {
		s.log.Error("starting a UI session", "err", err)
		s.loginPageCode(w, http.StatusInternalServerError, srv, next, "Couldn't sign in: "+err.Error())
		return
	}
	http.Redirect(w, r, srv.URLBase+next, http.StatusSeeOther)
}

// Failed sign-ins allowed per client address (see auth.Limiter).
const (
	loginMaxFailures = 10
	loginWindow      = 15 * time.Minute
)

// checkLogin checks a username and password sent by r's client, unless that
// client has failed too often lately: then wait is how long until it may
// try again, and nothing is checked.
func (s *Server) checkLogin(r *http.Request, user, pass string) (ok bool, wait time.Duration) {
	if s.login.KnownWrong(user, pass) {
		return false, 0 // the same wrong credentials again: not a new guess
	}
	client := clientAddr(r)
	if allowed, wait := s.limiter.Allow(client); !allowed {
		s.log.Warn("UI login refused: too many failed attempts", "remote", r.RemoteAddr)
		return false, max(wait, time.Second)
	}
	if !s.login.Check(user, pass) {
		s.limiter.Fail(client)
		s.log.Warn("UI login failed", "remote", r.RemoteAddr)
		return false, 0
	}
	s.limiter.Succeed(client)
	return true, 0
}

// clientAddr is the address r came from, without its port. Behind a reverse
// proxy it is the proxy's: X-Forwarded-For is not used, as any client could
// set it to dodge the limit.
func clientAddr(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func tooManyMessage(wait time.Duration) string {
	mins := int(math.Ceil(wait.Minutes()))
	unit := "minutes"
	if mins == 1 {
		unit = "minute"
	}
	return fmt.Sprintf("Too many failed sign-ins. Try again in %d %s.", mins, unit)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	srv := s.cfg.Load().Server
	if id, ok := sessionID(r, srv, s.login.Secret()); ok {
		if err := s.login.EndSession(r.Context(), id); err != nil {
			s.log.Error("ending a UI session", "err", err)
			http.Error(w, "couldn't sign out: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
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

// loginPage writes the sign-in form. It is sent with 401 but no
// WWW-Authenticate header, so the browser shows the page rather than its
// own basic auth prompt.
//
// The fields have no autofocus. When the page is reached from another
// improvearr page (signing out, a failed attempt), autofocus focuses the
// username before password manager extensions start listening, so clicking
// it fires no focus event and their autofill menu (e.g. Proton Pass's) never
// opens. The setup page leaves it out for the same reason.
func (s *Server) loginPage(w http.ResponseWriter, srv config.Server, next, msg string) {
	s.loginPageCode(w, http.StatusUnauthorized, srv, next, msg)
}

func (s *Server) loginPageCode(w http.ResponseWriter, code int, srv config.Server, next, msg string) {
	body := `<form method="post" action="` + html.EscapeString(srv.URLBase+"/login") + `">
<h1>improve<span>arr</span></h1>` + errorHTML(msg) + `
<label>Username<input name="username" autocomplete="username" required></label>
<label>Password<input name="password" type="password" autocomplete="current-password" required></label>
<input type="hidden" name="next" value="` + html.EscapeString(next) + `">
<button type="submit">Sign in</button>
</form>`
	writeAuthPage(w, code, "sign in", body)
}

func errorHTML(msg string) string {
	if msg == "" {
		return ""
	}
	return `<p class="err" role="alert">` + html.EscapeString(msg) + `</p>`
}

// writeAuthPage writes a page of the login or setup flow. These pages are
// self-contained (no scripts or assets), because nothing else is served
// until the user signs in or sets up a login.
func writeAuthPage(w http.ResponseWriter, code int, title, body string) {
	page := `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>improvearr: ` + html.EscapeString(title) + `</title>
<style>
:root{color-scheme:dark;font-family:system-ui,-apple-system,'Segoe UI',Roboto,sans-serif;font-size:14px}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:16px;background:#1f1f23;color:#e6e6e6;padding:16px}
form{width:100%;max-width:360px;background:#2a2a30;border:1px solid #3a3a42;border-radius:6px;padding:24px;display:flex;flex-direction:column;gap:12px}
h1{margin:0 0 4px;font-size:20px}h1 span{color:#5d9cec}
h2{margin:0;font-size:15px}
p{margin:0;line-height:1.45;color:#b4b4be}
label{display:flex;flex-direction:column;gap:4px;color:#9a9aa5}
label.check{flex-direction:row;align-items:flex-start;gap:8px;color:#e6e6e6;line-height:1.4}
label.check input{margin-top:3px}
input{font:inherit;color:#e6e6e6;background:#1f1f23;border:1px solid #3a3a42;border-radius:4px;padding:8px}
input:focus{outline:2px solid #5d9cec;outline-offset:-1px}
button{font:inherit;cursor:pointer;color:#fff;background:#5d9cec;border:0;border-radius:4px;padding:9px;margin-top:4px}
button.danger{background:transparent;color:#f05050;border:1px solid #f05050}
.err{margin:0;color:#f05050}
.warn{color:#f0ad4e}
.hint{font-size:12px;color:#9a9aa5}
details.skip{width:100%;max-width:360px;display:flex;flex-direction:column;align-items:center;gap:16px}
details.skip summary{list-style:none;cursor:pointer;color:#9a9aa5;border:1px solid #3a3a42;border-radius:4px;padding:7px 14px}
details.skip summary::-webkit-details-marker{display:none}
details.skip summary:hover,details.skip summary:focus-visible{color:#e6e6e6;border-color:#9a9aa5}
details.skip[open] summary{display:none}
</style></head><body>
` + body + `
</body></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(page))
}
