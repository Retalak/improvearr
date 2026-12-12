// Package api serves improvearr's REST API, source webhooks and the web UI.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/auth"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/settings"
	"github.com/Retalak/improvearr/internal/sources"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/update"
)

type Server struct {
	cfg     atomic.Pointer[config.Config] // replaced by SetConfig on reload
	eng     *engine.Engine
	store   *store.Store
	act     *activity.Log
	ui      fs.FS
	log     *slog.Logger
	version string
	done    chan struct{} // closed by Close, ends log streams

	prowlarr func() *sources.Prowlarr // set by SetProwlarr; nil or returning nil = no Prowlarr
	settings Settings                 // set by SetSettings; nil = the Settings page can't edit anything
	login    *auth.Manager            // set by SetLogin; nil = no login (the UI is open)
	updates  func() update.Info       // set by SetUpdates; nil = no update checker
	limiter  *auth.Limiter            // failed sign-ins per client

	refusedHosts sync.Map     // host names refused by checkHost, for logging each once
	refusedCount atomic.Int32 // entries in refusedHosts
}

// SetLogin sets the UI login. Without one the UI is open to anyone. Call it
// before serving.
func (s *Server) SetLogin(m *auth.Manager) { s.login = m }

// Settings reads and saves config.yml for the Settings page, and manages
// the API key. *reload.Reloader implements it.
type Settings interface {
	Settings(ctx context.Context) (*settings.Snapshot, error)
	SaveSettings(ctx context.Context, doc []byte, version string) (*settings.Result, error)
	RegenerateAPIKey(ctx context.Context) (string, error)
	DecodeSettingsEntity(ctx context.Context, kind string, doc []byte, out any) error
}

// SetSettings lets the Settings page edit the config through st. Call it
// before serving.
func (s *Server) SetSettings(st Settings) { s.settings = st }

func New(cfg *config.Config, eng *engine.Engine, st *store.Store, act *activity.Log, ui fs.FS, log *slog.Logger, version string) *Server {
	s := &Server{eng: eng, store: st, act: act, ui: ui, log: log, version: version, done: make(chan struct{}),
		limiter: auth.NewLimiter(loginMaxFailures, loginWindow)}
	s.cfg.Store(cfg)
	return s
}

// SetConfig replaces the config the server reads (auth, the Config page and
// instance listing), for a config reload. The config must not be modified
// after it is passed in.
func (s *Server) SetConfig(cfg *config.Config) { s.cfg.Store(cfg) }

// SetProwlarr gives the server the running Prowlarr poller, which it lists
// under Apps with its sync status. poller returns nil while none is configured.
// Call it before serving.
func (s *Server) SetProwlarr(poller func() *sources.Prowlarr) { s.prowlarr = poller }

// SetUpdates gives the server the update checker's latest result, shown in
// the status response and at /api/v1/update. Call it before serving.
func (s *Server) SetUpdates(info func() update.Info) { s.updates = info }

// Close ends open log streams so the HTTP server can shut down promptly.
// Register it with http.Server.RegisterOnShutdown.
func (s *Server) Close() { close(s.done) }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// UI-facing API (API key or basic auth)
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("GET /api/v1/candidates", s.listCandidates)
	mux.HandleFunc("POST /api/v1/candidates/{id}/force", s.forceCandidate)
	mux.HandleFunc("POST /api/v1/candidates/{id}/reject", s.rejectCandidate)
	mux.HandleFunc("GET /api/v1/settings", s.getSettings)
	mux.HandleFunc("PUT /api/v1/settings", s.putSettings)
	mux.HandleFunc("GET /api/v1/settings/apikey", s.getAPIKey)
	mux.HandleFunc("POST /api/v1/settings/apikey/regenerate", s.regenerateAPIKey)
	mux.HandleFunc("POST /api/v1/settings/test", s.testConnection)
	mux.HandleFunc("POST /api/v1/settings/profiles", s.listProfiles)
	mux.HandleFunc("GET /api/v1/update", s.getUpdate)
	mux.HandleFunc("GET /api/v1/logs", s.getLogs)
	mux.HandleFunc("GET /api/v1/logs/stream", s.streamLogs)

	// Sources
	mux.HandleFunc("POST /api/v1/releases", s.submitRelease)                      // generic JSON
	mux.HandleFunc("POST /api/v1/webhook/autobrr", s.autobrrWebhook)              // autobrr "Webhook" action
	mux.HandleFunc("POST /compat/{instance}/api/v3/release/push", s.compatPush)   // autobrr Sonarr/Radarr action
	mux.HandleFunc("GET /compat/{instance}/api/v3/system/status", s.compatStatus) // autobrr connection test

	// Unknown API paths get a JSON 404 rather than falling through to the UI.
	mux.HandleFunc("GET /api/", s.apiNotFound)
	mux.HandleFunc("GET /compat/", s.apiNotFound)

	mux.HandleFunc("GET /api/v1/settings/login", s.getLogin)
	mux.HandleFunc("PUT /api/v1/settings/login", s.putLogin)
	mux.HandleFunc("POST /api/v1/settings/login/disable", s.disableLogin)

	mux.HandleFunc("POST /login", s.loginForm)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("POST /setup", s.setupForm)
	mux.HandleFunc("GET /", s.serveUI)
	return s.checkHost(crossOriginProtection(withBase(s.cfg.Load().Server.URLBase, s.auth(mux))))
}

// checkHost refuses requests for a host name that isn't in
// server.allowed_hosts (see config.HostAllowed), which is what a DNS
// rebinding attack sends.
func (s *Server) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if config.HostAllowed(s.cfg.Load().Server.AllowedHosts, r.Host) {
			next.ServeHTTP(w, r)
			return
		}
		// Each refused host is logged once (up to 100), so a misconfigured
		// client doesn't flood the log.
		if _, seen := s.refusedHosts.LoadOrStore(r.Host, true); !seen && s.refusedCount.Add(1) <= 100 {
			s.log.Warn("request refused: host name not in server.allowed_hosts", "host", r.Host, "remote", s.clientAddrs(r))
		}
		http.Error(w, fmt.Sprintf("improvearr isn't set up to be reached as %q: add it to server.allowed_hosts in config.yml", r.Host),
			http.StatusMisdirectedRequest)
	})
}

// crossOriginProtection refuses requests that change something (POST, PUT
// and so on) when a browser sends them from another site. Without it, any
// web page could post the setup form and turn the login off, or sign the
// browser out. Requests from other programs (autobrr, scripts) send none of
// the headers it reads, and are let through.
func crossOriginProtection(next http.Handler) http.Handler {
	p := http.NewCrossOriginProtection()
	p.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
	}))
	return p.Handler(next)
}

// withBase serves next under the sub path base (server.url_base), so routes
// and auth see paths without it. base is fixed for the life of the process:
// changing it requires a restart.
func withBase(base string, next http.Handler) http.Handler {
	if base == "" {
		return next
	}
	strip := http.StripPrefix(base, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == base {
			target := base + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusMovedPermanently)
			return
		}
		if !strings.HasPrefix(r.URL.Path, base+"/") {
			http.NotFound(w, r)
			return
		}
		strip.ServeHTTP(w, r)
	})
}

// auth: /api and /compat accept the API key (header or ?apikey=) or basic auth.
// With a login enabled (see package auth), the UI needs a session cookie from
// the login form (see login.go), or a basic auth header sent without being
// asked for, e.g. by a reverse proxy. The UI never challenges for basic auth:
// browsers would then send those credentials to other apps on the same site.
// Until a login is set up, the UI shows the setup page instead (setup.go).
func (s *Server) auth(next http.Handler) http.Handler {
	eq := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	// basicOK checks a basic auth header, if r has one. tooMany is set when
	// its client has failed to sign in too often lately.
	basicOK := func(r *http.Request) (ok, tooMany bool) {
		u, p, has := r.BasicAuth()
		if !has || s.login.Mode() != auth.Enabled {
			return false, false
		}
		ok, wait := s.checkLogin(r, u, p)
		return ok, wait > 0
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv := s.cfg.Load().Server
		isAPI := strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/compat/")
		if isAPI {
			key := r.Header.Get("X-Api-Key")
			if key == "" {
				key = r.URL.Query().Get("apikey")
			}
			if key != "" && eq(key, srv.APIKey) {
				next.ServeHTTP(w, r)
				return
			}
			switch ok, tooMany := basicOK(r); {
			case ok:
				next.ServeHTTP(w, r)
			case tooMany:
				writeErr(w, http.StatusTooManyRequests, errors.New("too many failed sign-ins; try again later"))
			default:
				writeErr(w, http.StatusUnauthorized, errors.New("invalid or missing api key"))
			}
			return
		}
		switch s.login.Mode() {
		case auth.Disabled:
			next.ServeHTTP(w, r)
			return
		case auth.Unset:
			if r.Method == http.MethodPost && r.URL.Path == "/setup" {
				next.ServeHTTP(w, r)
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				s.setupPage(w, srv, safeNext(requestTarget(r)), "", false)
				return
			}
			http.Error(w, "set up a login first", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && (r.URL.Path == "/login" || r.URL.Path == "/logout") {
			next.ServeHTTP(w, r)
			return
		}
		if s.sessionOK(r) {
			next.ServeHTTP(w, r)
			return
		}
		if ok, _ := basicOK(r); ok {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			s.loginPage(w, srv, safeNext(requestTarget(r)), "")
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// requestTarget is the path and query the request asked for.
func requestTarget(r *http.Request) string {
	if r.URL.RawQuery != "" {
		return r.URL.Path + "?" + r.URL.RawQuery
	}
	return r.URL.Path
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	counts, err := s.store.Counts(r.Context())
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	// The queue's size as the queue shows it: each group of held releases once.
	queued, err := s.store.CountEntries(r.Context(), store.StatusHeld)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	type instStatus struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Mode   string `json:"mode,omitempty"`
		DryRun bool   `json:"dryRun,omitempty"`
		OK     bool   `json:"ok"`
		Error  string `json:"error,omitempty"`
		// Sync is set for Prowlarr: its last and next sync.
		Sync *sources.SyncStatus `json:"sync,omitempty"`
	}
	var insts, clients, monitoring []instStatus
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cfg := s.cfg.Load()
	for _, list := range [][]config.ArrInstance{cfg.Sonarr, cfg.Radarr} {
		for _, ic := range list {
			in, ok := s.eng.Instance(ic.Name)
			if !ok {
				continue // mid-reload: the engine has not picked up this instance yet
			}
			st := instStatus{Name: ic.Name, Kind: string(in.Client.Kind), Mode: ic.Mode, DryRun: ic.DryRun, OK: true}
			if err := in.Client.Ping(ctx); err != nil {
				st.OK, st.Error = false, err.Error()
			}
			insts = append(insts, st)
		}
	}
	if s.prowlarr != nil {
		if p := s.prowlarr(); p != nil {
			sync := p.Sync()
			st := instStatus{Name: "Prowlarr", Kind: "indexers", OK: true, Sync: &sync}
			if err := p.Ping(ctx); err != nil {
				st.OK, st.Error = false, err.Error()
			}
			insts = append(insts, st)
		}
	}
	for _, dc := range s.eng.DownloadClients() {
		st := instStatus{Name: dc.Name(), Kind: dc.Protocol(), OK: true}
		if err := dc.Ping(ctx); err != nil {
			st.OK, st.Error = false, err.Error()
		}
		clients = append(clients, st)
	}
	if tr := s.eng.Tracearr(); tr != nil {
		st := instStatus{Name: "Tracearr", Kind: "playback", OK: true}
		if err := tr.Ping(ctx); err != nil {
			st.OK, st.Error = false, err.Error()
		}
		monitoring = append(monitoring, st)
	}
	writeJSON(w, 200, map[string]any{"version": s.version, "counts": counts, "queued": queued, "instances": insts,
		"downloadClients": clients, "monitoring": monitoring, "update": s.updateInfo()})
}

// updateInfo is the running build and the last update check, nil without a checker.
func (s *Server) updateInfo() *update.Info {
	if s.updates == nil {
		return nil
	}
	in := s.updates()
	return &in
}

// getUpdate returns the running build and the result of the last update check.
func (s *Server) getUpdate(w http.ResponseWriter, r *http.Request) {
	in := s.updateInfo()
	if in == nil {
		d := update.Describe(s.version, "")
		d.Enabled = false
		in = &d
	}
	writeJSON(w, 200, in)
}

// listCandidates returns candidates, newest first. Query parameters: status,
// instance and protocol (each comma-separated), q (words that must all appear
// in the title, media, indexer, source or reason), unmatched (exclude: only
// releases the *arr matched to something; only: only those it matched to
// nothing), limit (default 200, at most 1000), offset, and group=1 to page by
// entry, where releases sharing a group key count as one and are never split
// across pages, and entries come soonest due first. The X-Total-Count header
// holds the number of matching entries.
func (s *Server) listCandidates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opts := store.PageOpts{}
	opts.Limit, _ = strconv.Atoi(q.Get("limit"))
	opts.Offset, _ = strconv.Atoi(q.Get("offset"))
	opts.Grouped, _ = strconv.ParseBool(q.Get("group"))
	for _, st := range list(q.Get("status")) {
		opts.Statuses = append(opts.Statuses, store.Status(st))
	}
	opts.Instances = list(q.Get("instance"))
	opts.Protocols = list(q.Get("protocol"))
	opts.Search = q.Get("q")
	switch u := store.UnmatchedFilter(q.Get("unmatched")); u {
	case store.UnmatchedAny, store.UnmatchedExclude, store.UnmatchedOnly:
		opts.Unmatched = u
	default:
		writeErr(w, 400, fmt.Errorf("unmatched must be %q or %q", store.UnmatchedExclude, store.UnmatchedOnly))
		return
	}
	cs, total, err := s.store.Page(r.Context(), opts)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if cs == nil {
		cs = []store.Candidate{}
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	writeJSON(w, 200, cs)
}

// list splits a comma-separated query parameter, dropping empty entries.
func list(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// forceCandidate grabs a held release or imports a downloaded one now, bypassing timing gates.
func (s *Server) forceCandidate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	c, err := s.eng.Force(r.Context(), id)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) rejectCandidate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.eng.Reject(r.Context(), id); err != nil {
		writeErr(w, 400, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errNoSettings = errors.New("settings can't be edited in this build")

// settingsErr maps a settings error to its status: 409 when the file changed
// underneath the page, 400 for settings that were rejected, 500 otherwise.
func settingsErr(w http.ResponseWriter, err error) {
	var invalid *settings.InvalidError
	switch {
	case errors.Is(err, settings.ErrConflict):
		writeErr(w, http.StatusConflict, err)
	case errors.As(err, &invalid):
		writeErr(w, http.StatusBadRequest, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// getSettings returns config.yml for the Settings page, secrets masked.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	if s.settings == nil {
		writeErr(w, http.StatusNotImplemented, errNoSettings)
		return
	}
	snap, err := s.settings.Settings(r.Context())
	if err != nil {
		settingsErr(w, err)
		return
	}
	writeJSON(w, 200, snap)
}

// putSettings saves the edited settings ({"version": …, "config": {…}}) to
// config.yml and applies them.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	if s.settings == nil {
		writeErr(w, http.StatusNotImplemented, errNoSettings)
		return
	}
	var req struct {
		Version string          `json:"version"`
		Config  json.RawMessage `json:"config"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(req.Config) == 0 || req.Config[0] != '{' {
		writeErr(w, 400, errors.New(`"config" must be an object`))
		return
	}
	if err := checkAllowedHosts(req.Config, r.Host); err != nil {
		writeErr(w, 400, err)
		return
	}
	res, err := s.settings.SaveSettings(r.Context(), req.Config, req.Version)
	if err != nil {
		settingsErr(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// checkAllowedHosts refuses a settings document whose server.allowed_hosts
// would refuse host, the name this request reached improvearr by: saving it
// would lock the page that saves it out.
func checkAllowedHosts(doc json.RawMessage, host string) error {
	var d struct {
		Server struct {
			AllowedHosts []string `json:"allowed_hosts"`
		} `json:"server"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil // not this check's to report: saving rejects it
	}
	hosts, err := config.NormalizeAllowedHosts(d.Server.AllowedHosts)
	if err != nil {
		return nil // likewise
	}
	if !config.HostAllowed(hosts, host) {
		return fmt.Errorf("server.allowed_hosts doesn't include %q, the name this page reached improvearr by: "+
			"add it, or this page would be locked out", hostOnly(host))
	}
	return nil
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}

// getAPIKey returns the API key in use, for the Settings page's reveal button.
func (s *Server) getAPIKey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"key": s.cfg.Load().Server.APIKey})
}

// regenerateAPIKey replaces the API key saved in the database and returns the new one.
func (s *Server) regenerateAPIKey(w http.ResponseWriter, r *http.Request) {
	if s.settings == nil {
		writeErr(w, http.StatusNotImplemented, errNoSettings)
		return
	}
	k, err := s.settings.RegenerateAPIKey(r.Context())
	if err != nil {
		settingsErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"key": k})
}

// submitTo submits a release to one named instance, or to every instance of a kind.
func (s *Server) submitTo(ctx context.Context, instance, kind string, rel engine.Release) ([]*store.Candidate, error) {
	var names []string
	switch {
	case instance != "":
		names = []string{instance}
	case kind == "sonarr" || kind == "radarr":
		for _, in := range s.eng.InstancesOfKind(arr.Kind(kind)) {
			names = append(names, in.Config.Name)
		}
	default:
		return nil, errors.New(`specify "instance" or "type" (sonarr|radarr)`)
	}
	var out []*store.Candidate
	var errs []error
	for _, n := range names {
		c, err := s.eng.Submit(ctx, n, rel)
		if err != nil {
			if !errors.Is(err, store.ErrDuplicate) {
				errs = append(errs, err)
				s.act.Errorf("%s: release from %s could not be evaluated: %v", n, rel.Source, err)
			}
			continue
		}
		out = append(out, c)
	}
	return out, errors.Join(errs...)
}

// maxReleaseBody caps a release submitted by a source (the generic API,
// autobrr's webhook and the Sonarr/Radarr push compat endpoint). A release
// is a few short fields; even a magnet link with a hundred trackers is about
// 15 KiB, so this leaves room while stopping a client from making the
// server buffer an endless body.
const maxReleaseBody = 64 << 10

// decodeRelease decodes a release request's JSON body into v. It writes the
// error response and returns false if the body is too large (413) or not
// valid JSON (400).
func decodeRelease(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxReleaseBody)).Decode(v)
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return true
	case errors.As(err, &tooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("request body is larger than %d KiB", maxReleaseBody>>10))
	default:
		writeErr(w, http.StatusBadRequest, err)
	}
	return false
}

type releaseRequest struct {
	engine.Release
	Instance string `json:"instance"`
	Type     string `json:"type"`
}

func (s *Server) submitRelease(w http.ResponseWriter, r *http.Request) {
	var req releaseRequest
	if !decodeRelease(w, r, &req) {
		return
	}
	if req.Source == "" {
		req.Source = "api"
	}
	cs, err := s.submitTo(r.Context(), req.Instance, req.Type, req.Release)
	if err != nil && len(cs) == 0 {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, cs)
}

// autobrrWebhook accepts autobrr's Webhook action. Suggested payload:
//
//	{"release_name":"{{ .TorrentName }}","download_url":"{{ .TorrentUrl }}","magnet":"{{ .MagnetURI }}",
//	 "indexer":"{{ .Indexer }}","size":{{ .Size }},"type":"sonarr"}
func (s *Server) autobrrWebhook(w http.ResponseWriter, r *http.Request) {
	var p struct {
		ReleaseName string          `json:"release_name"`
		DownloadURL string          `json:"download_url"`
		Magnet      string          `json:"magnet"`
		Indexer     string          `json:"indexer"`
		Size        json.RawMessage `json:"size"`
		Protocol    string          `json:"protocol"`
		Instance    string          `json:"instance"`
		Type        string          `json:"type"`
	}
	if !decodeRelease(w, r, &p) {
		return
	}
	size, _ := strconv.ParseInt(strings.Trim(string(p.Size), `"`), 10, 64)
	rel := engine.Release{
		Title: p.ReleaseName, DownloadURL: p.DownloadURL, MagnetURL: p.Magnet, Indexer: p.Indexer,
		Size: size, Protocol: p.Protocol, Source: "autobrr",
	}
	cs, err := s.submitTo(r.Context(), p.Instance, p.Type, rel)
	if err != nil && len(cs) == 0 {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, cs)
}

// compatPush mimics Sonarr/Radarr's POST /api/v3/release/push so autobrr's
// built-in Sonarr/Radarr actions can target improvearr directly: set the
// action's host to http://improvearr:7979/compat/<instance> and the API key to
// improvearr's key.
func (s *Server) compatPush(w http.ResponseWriter, r *http.Request) {
	var p arr.PushRelease
	if !decodeRelease(w, r, &p) {
		return
	}
	inst := r.PathValue("instance")
	c, err := s.eng.Submit(r.Context(), inst, engine.Release{
		Title: p.Title, DownloadURL: p.DownloadURL, MagnetURL: p.MagnetURL, Protocol: p.Protocol,
		Indexer: p.Indexer, Size: p.Size, PublishDate: p.PublishDate, Source: "autobrr",
	})
	type resp struct {
		Title      string   `json:"title"`
		Approved   bool     `json:"approved"`
		Rejected   bool     `json:"rejected"`
		Rejections []string `json:"rejections"`
	}
	out := resp{Title: p.Title, Rejections: []string{}}
	switch {
	case errors.Is(err, store.ErrDuplicate):
		out.Rejected, out.Rejections = true, []string{"already seen by improvearr"}
	case err != nil:
		s.act.Errorf("%s: release from autobrr could not be evaluated: %v", inst, err)
		writeErr(w, 400, err)
		return
	case c.Status == store.StatusRejected:
		out.Rejected, out.Rejections = true, []string{c.Reason}
	default:
		out.Approved = true // accepted by improvearr (held / queued for push)
	}
	writeJSON(w, 200, []resp{out})
}

// compatStatus mimics Sonarr/Radarr's GET /api/v3/system/status, which
// autobrr calls when testing a Sonarr/Radarr action's connection. It fails
// with 404 when <instance> is not a configured instance, so a wrong host
// path shows up in the test instead of when the first release is pushed.
func (s *Server) compatStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("instance")
	in, ok := s.eng.Instance(name)
	if !ok {
		writeErr(w, http.StatusNotFound, fmt.Errorf("unknown instance %q: use the name of a sonarr/radarr instance from improvearr's config", name))
		return
	}
	appName := "Radarr"
	if in.Client.Kind == arr.Sonarr {
		appName = "Sonarr"
	}
	writeJSON(w, 200, map[string]any{
		"appName":      appName,
		"instanceName": "improvearr (" + name + ")",
		"version":      s.version,
	})
}

func (s *Server) apiNotFound(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusNotFound, fmt.Errorf("no such endpoint: %s %s", r.Method, r.URL.Path))
}

// getLogs returns the most recent activity log entries (?lines=, default 500).
func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if n <= 0 {
		n = 500
	}
	writeJSON(w, 200, map[string]any{"file": s.act.Path(), "entries": s.act.Recent(n)})
}

// streamLogs is a server-sent event stream of the activity log. It starts
// with a "reset" event holding the recent entries (?lines=, default 500), then
// sends one "entry" event per new line. EventSource cannot set headers, so the
// UI passes the API key as ?apikey=.
func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, errors.New("streaming not supported"))
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if n <= 0 {
		n = 500
	}
	backlog, ch, unsubscribe := s.act.Subscribe(n)
	defer unsubscribe()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: don't buffer the stream
	w.WriteHeader(200)
	send := func(event string, v any) bool {
		b, _ := json.Marshal(v)
		if _, err := w.Write([]byte("event: " + event + "\ndata: " + string(b) + "\n\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if !send("reset", backlog) {
		return
	}
	ping := time.NewTicker(25 * time.Second) // keep proxies from closing an idle stream
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case e := <-ch:
			if !send("entry", e) {
				return
			}
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path != "" && path != "index.html" {
		if f, err := s.ui.Open(path); err == nil {
			f.Close()
			http.FileServerFS(s.ui).ServeHTTP(w, r)
			return
		}
	}
	// SPA fallback: serve index.html with the API key injected (like the *arrs do),
	// so the UI can call the API. Protect the UI with a username and password if it is exposed.
	idx, err := fs.ReadFile(s.ui, "index.html")
	if err != nil {
		http.Error(w, "web UI not built: run `make ui`", http.StatusNotFound)
		return
	}
	srv := s.cfg.Load().Server
	// <base> makes the UI's relative asset URLs work under server.url_base,
	// whatever path the SPA fallback was served at. It goes first in <head>
	// so it applies to every URL after it.
	baseTag := `<base href="` + html.EscapeString(srv.URLBase) + `/">`
	inject := `<script>window.__IMPROVEARR__={apiKey:"` + html.EscapeString(srv.APIKey) +
		`",urlBase:"` + html.EscapeString(srv.URLBase) + `",login:` + strconv.FormatBool(s.login.Mode() == auth.Enabled) + `}</script>`
	page := string(idx)
	if i := strings.Index(page, "<head>"); i >= 0 {
		page = page[:i+len("<head>")] + baseTag + page[i+len("<head>"):]
	} else {
		inject = baseTag + inject
	}
	page = strings.Replace(page, "</head>", inject+"</head>", 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}
