package api

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"strconv"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
)

// Until a login is set up, the UI shows a setup page instead: set a username
// and password, or go on without a login after acknowledging the risk. The
// page is self-contained, so the UI (and the API key it carries) is not
// served until one of the two is chosen. The Settings page changes the
// login later through /api/v1/settings/login.

func (s *Server) loginEnabled() bool { return s.login.Mode() == auth.Enabled }

const noLoginWarning = `Without a login, anyone who can reach improvearr can use it: change its settings, ` +
	`grab and import releases, and read its API key, which gives full access to its API. ` +
	`Only do this if improvearr is protected another way, such as a reverse proxy that asks for its own login, ` +
	`or a network that only you can reach.`

// setupPage writes the form that sets up the login. The option to go on
// without one is folded away behind a button (a <details>, as the page has
// no scripts); skipOpen unfolds it, for an error from that form.
func (s *Server) setupPage(w http.ResponseWriter, srv config.Server, next, msg string, skipOpen bool) {
	minLen := strconv.Itoa(auth.MinPasswordLength)
	open, createErr, skipErr := "", errorHTML(msg), ""
	if skipOpen {
		open, createErr, skipErr = " open", "", errorHTML(msg)
	}
	action := html.EscapeString(srv.URLBase + "/setup")
	nextField := `<input type="hidden" name="next" value="` + html.EscapeString(next) + `">`
	body := `<form method="post" autocomplete="off" action="` + action + `">
<h1>improve<span>arr</span></h1>
<h2>Set up a login</h2>
<p>Choose a username and password for improvearr. They are stored in its database as a hash, never as they are.</p>` + createErr + `
<label>Username<input name="username" autocomplete="username" required></label>
<label>Password<input name="password" type="password" autocomplete="new-password" minlength="` + minLen + `" required></label>
<label>Repeat password<input name="confirm" type="password" autocomplete="new-password" minlength="` + minLen + `" required></label>
<p class="hint">At least ` + minLen + ` characters.</p>
<input type="hidden" name="action" value="create">` + nextField + `
<button type="submit">Save and sign in</button>
</form>
<details class="skip"` + open + `>
<summary>Continue without a login</summary>
<form method="post" action="` + action + `">
<h2>Continue without a login</h2>
<p class="warn">` + html.EscapeString(noLoginWarning) + `</p>` + skipErr + `
<label class="check"><input type="checkbox" name="ack" required>I understand the risk. improvearr is protected another way.</label>
<input type="hidden" name="action" value="skip">` + nextField + `
<button type="submit" class="danger">Continue without a login</button>
</form>
</details>`
	writeAuthPage(w, http.StatusUnauthorized, "set up a login", body)
}

func (s *Server) setupForm(w http.ResponseWriter, r *http.Request) {
	srv := s.cfg.Load().Server
	next := safeNext(r.PostFormValue("next"))
	if s.login == nil || s.login.Mode() != auth.Unset {
		// Already chosen: the login can only be changed from the Settings page.
		http.Redirect(w, r, srv.URLBase+next, http.StatusSeeOther)
		return
	}
	switch r.PostFormValue("action") {
	case "create":
		u, p := r.PostFormValue("username"), r.PostFormValue("password")
		if p != r.PostFormValue("confirm") {
			s.setupPage(w, srv, next, "The passwords don't match.", false)
			return
		}
		if err := s.login.Set(r.Context(), u, p); err != nil {
			s.setupPage(w, srv, next, capitalize(err.Error())+".", false)
			return
		}
		s.log.Info("UI login set up", "remote", s.clientAddrs(r))
		s.act.Printf(activity.Info, "web UI login set up")
		if err := s.startSession(w, r); err != nil {
			s.log.Error("starting a UI session", "err", err)
		}
	case "skip":
		if r.PostFormValue("ack") == "" {
			s.setupPage(w, srv, next, "Tick the box to confirm that improvearr is protected another way.", true)
			return
		}
		if err := s.login.Disable(r.Context()); err != nil {
			s.setupPage(w, srv, next, err.Error(), true)
			return
		}
		s.logNoLogin(r)
	default:
		s.setupPage(w, srv, next, "", false)
		return
	}
	http.Redirect(w, r, srv.URLBase+next, http.StatusSeeOther)
}

func (s *Server) logNoLogin(r *http.Request) {
	s.log.Warn("UI login turned off: anyone who can reach improvearr can use it", "remote", s.clientAddrs(r))
	s.act.Printf(activity.Info, "warning: web UI login turned off; anyone who can reach improvearr can use it")
}

func capitalize(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// loginRequest changes the login from the Settings page. With a login
// enabled, the current username and password must be given too.
type loginRequest struct {
	CurrentUsername string `json:"current_username"`
	CurrentPassword string `json:"current_password"`
	Username        string `json:"username"`
	Password        string `json:"password"`
}

var errNoLogin = errors.New("this server has no login settings")

func (s *Server) readLoginRequest(w http.ResponseWriter, r *http.Request) (*loginRequest, bool) {
	if s.login == nil {
		writeErr(w, http.StatusNotImplemented, errNoLogin)
		return nil, false
	}
	var req loginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return nil, false
	}
	if s.loginEnabled() {
		switch ok, wait := s.checkLogin(r, req.CurrentUsername, req.CurrentPassword); {
		case wait > 0:
			writeErr(w, http.StatusTooManyRequests, errors.New(tooManyMessage(wait)))
			return nil, false
		case !ok:
			s.log.Warn("login change refused: wrong current username or password", "remote", s.clientAddrs(r))
			writeErr(w, http.StatusForbidden, errors.New("The current username or password is wrong."))
			return nil, false
		}
	}
	return &req, true
}

func (s *Server) getLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"mode": s.login.Mode()})
}

// putLogin sets a new username and password, and signs this browser in
// with them (the change signs everyone else out).
func (s *Server) putLogin(w http.ResponseWriter, r *http.Request) {
	req, ok := s.readLoginRequest(w, r)
	if !ok {
		return
	}
	if err := auth.Validate(req.Username, req.Password); err != nil {
		writeErr(w, 400, errors.New(capitalize(err.Error())))
		return
	}
	was := s.login.Mode()
	if err := s.login.Set(r.Context(), req.Username, req.Password); err != nil {
		writeErr(w, 500, err)
		return
	}
	what := "changed"
	if was != auth.Enabled {
		what = "set up"
	}
	s.log.Info("UI login "+what+" from the web UI", "remote", s.clientAddrs(r))
	s.act.Printf(activity.Info, "web UI login %s; other browsers are signed out", what)
	if err := s.startSession(w, r); err != nil {
		s.log.Error("starting a UI session", "err", err)
	}
	writeJSON(w, 200, map[string]any{"mode": s.login.Mode()})
}

func (s *Server) disableLogin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.readLoginRequest(w, r); !ok {
		return
	}
	if err := s.login.Disable(r.Context()); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.logNoLogin(r)
	writeJSON(w, 200, map[string]any{"mode": s.login.Mode()})
}
