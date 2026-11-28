package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/settings"
	"github.com/Retalak/improvearr/internal/sources"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/tracearr"
)

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	insts := []*engine.Instance{
		{Config: config.ArrInstance{Name: "radarr"}, Client: arr.New("radarr", arr.Radarr, "http://radarr:7878", "x")},
		{Config: config.ArrInstance{Name: "sonarr"}, Client: arr.New("sonarr", arr.Sonarr, "http://sonarr:8989", "x")},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := engine.New(nil, insts, nil, nil, log)
	ui := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	return New(cfg, eng, nil, nil, ui, log, "1.2.3").Handler()
}

func get(t *testing.T, h http.Handler, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Api-Key", "key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s: response is not JSON (%v): %q", path, err, rec.Body.String())
	}
	return rec, body
}

// autobrr's Sonarr/Radarr connection test calls GET <host>/api/v3/system/status.
func TestCompatSystemStatus(t *testing.T) {
	h := newTestServer(t)
	for path, app := range map[string]string{
		"/compat/radarr/api/v3/system/status": "Radarr",
		"/compat/sonarr/api/v3/system/status": "Sonarr",
	} {
		rec, body := get(t, h, path)
		if rec.Code != 200 || body["appName"] != app || body["version"] != "1.2.3" {
			t.Errorf("GET %s = %d %v", path, rec.Code, body)
		}
	}
	if rec, body := get(t, h, "/compat/nope/api/v3/system/status"); rec.Code != 404 {
		t.Errorf("unknown instance = %d %v, want 404", rec.Code, body)
	}
}

func TestUnknownAPIPathIsJSON404(t *testing.T) {
	h := newTestServer(t)
	for _, path := range []string{"/compat/radarr/api/v3/movie", "/api/v1/nope"} {
		if rec, _ := get(t, h, path); rec.Code != 404 {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
}

// /api/v1/status reports Tracearr under "monitoring", and omits it when unconfigured.
func TestStatusMonitoring(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	ui := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	status := func(tr *tracearr.Client) []any {
		t.Helper()
		h := New(cfg, engine.New(st, nil, nil, tr, log), st, nil, ui, log, "1.2.3").Handler()
		rec, body := get(t, h, "/api/v1/status")
		if rec.Code != 200 {
			t.Fatalf("status %d: %v", rec.Code, body)
		}
		m, _ := body["monitoring"].([]any)
		return m
	}

	if m := status(nil); len(m) != 0 {
		t.Fatalf("monitoring without tracearr = %v, want empty", m)
	}

	code := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	m := status(tracearr.New(srv.URL, "trr_pub_x", "", 0))
	if len(m) != 1 || m[0].(map[string]any)["name"] != "Tracearr" || m[0].(map[string]any)["ok"] != true {
		t.Fatalf("monitoring with reachable tracearr = %v", m)
	}

	code = http.StatusUnauthorized
	m = status(tracearr.New(srv.URL, "trr_pub_x", "", time.Nanosecond))
	if len(m) != 1 || m[0].(map[string]any)["ok"] != false || m[0].(map[string]any)["error"] == "" {
		t.Fatalf("monitoring with rejected key = %v", m)
	}
}

// /api/v1/status lists Prowlarr under "instances" (Apps) with its sync status,
// and omits it when unconfigured.
func TestStatusProwlarr(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	ui := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	status := func(p *sources.Prowlarr) []any {
		t.Helper()
		srv := New(cfg, engine.New(st, nil, nil, nil, log), st, nil, ui, log, "1.2.3")
		srv.SetProwlarr(func() *sources.Prowlarr { return p })
		rec, body := get(t, srv.Handler(), "/api/v1/status")
		if rec.Code != 200 {
			t.Fatalf("status %d: %v", rec.Code, body)
		}
		m, _ := body["instances"].([]any)
		return m
	}

	if m := status(nil); len(m) != 0 {
		t.Fatalf("instances without prowlarr = %v, want empty", m)
	}

	prowlarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer prowlarr.Close()
	m := status(sources.NewProwlarr(config.Prowlarr{URL: prowlarr.URL}, nil, nil, log, nil))
	if len(m) != 1 {
		t.Fatalf("instances with prowlarr = %v", m)
	}
	p := m[0].(map[string]any)
	if p["name"] != "Prowlarr" || p["ok"] != true || p["sync"] == nil {
		t.Fatalf("prowlarr = %v", p)
	}
}

func TestSetConfigChangesAPIKey(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ui := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	s := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, ui, log, "1")
	h := s.Handler()
	code := func(key string) int {
		req := httptest.NewRequest("GET", "/api/v1/settings/apikey", nil)
		req.Header.Set("X-Api-Key", key)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code("key") != 200 {
		t.Fatal("old key should work before reload")
	}
	next := &config.Config{}
	next.Server.APIKey = "new"
	s.SetConfig(next)
	if code("key") != 401 || code("new") != 200 {
		t.Fatal("reloaded key not used")
	}
}

func newBaseServer(t *testing.T, base string) http.Handler {
	t.Helper()
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	cfg.Server.URLBase = base
	insts := []*engine.Instance{
		{Config: config.ArrInstance{Name: "radarr"}, Client: arr.New("radarr", arr.Radarr, "http://radarr:7878", "x")},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ui := fstest.MapFS{
		"index.html": {Data: []byte(`<html><head><script src="./assets/a.js"></script></head></html>`)},
		"logo.svg":   {Data: []byte("<svg/>")},
	}
	return New(cfg, engine.New(nil, insts, nil, nil, log), nil, nil, ui, log, "1.2.3").Handler()
}

func TestURLBase(t *testing.T) {
	h := newBaseServer(t, "/improvearr")
	do := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Api-Key", "key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := do("/improvearr?x=1"); rec.Code != 301 || rec.Header().Get("Location") != "/improvearr/?x=1" {
		t.Errorf("base without slash = %d %q, want redirect to /improvearr/?x=1", rec.Code, rec.Header().Get("Location"))
	}
	for _, path := range []string{"/", "/api/v1/settings/apikey", "/compat/radarr/api/v3/system/status", "/improvearrx/", "/logo.svg"} {
		if rec := do(path); rec.Code != 404 {
			t.Errorf("GET %s outside the base = %d, want 404", path, rec.Code)
		}
	}
	if rec, body := get(t, h, "/improvearr/compat/radarr/api/v3/system/status"); rec.Code != 200 || body["appName"] != "Radarr" {
		t.Errorf("compat under base = %d %v", rec.Code, body)
	}
	if rec, _ := get(t, h, "/improvearr/api/v1/settings/apikey"); rec.Code != 200 {
		t.Errorf("api under base = %d", rec.Code)
	}
	if rec, _ := get(t, h, "/improvearr/api/v1/nope"); rec.Code != 404 {
		t.Errorf("unknown api path under base = %d, want JSON 404", rec.Code)
	}
	// The API key is still required under the base.
	req := httptest.NewRequest("GET", "/improvearr/api/v1/settings/apikey", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("api under base without key = %d, want 401", rec.Code)
	}
	if rec := do("/improvearr/logo.svg"); rec.Code != 200 || rec.Body.String() != "<svg/>" {
		t.Errorf("static file under base = %d %q", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/improvearr/", "/improvearr/some/deep/path"} {
		rec := do(path)
		page := rec.Body.String()
		if rec.Code != 200 || !strings.HasPrefix(page, `<html><head><base href="/improvearr/"><script src="./assets/a.js">`) ||
			!strings.Contains(page, `urlBase:"/improvearr"`) {
			t.Errorf("GET %s = %d %q", path, rec.Code, page)
		}
	}
}

func TestNoURLBaseServesAtRoot(t *testing.T) {
	h := newBaseServer(t, "")
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if page := rec.Body.String(); rec.Code != 200 || !strings.Contains(page, `<base href="/">`) || !strings.Contains(page, `urlBase:""`) {
		t.Errorf("GET / = %d %q", rec.Code, page)
	}
}

// Without a settings backend the Settings endpoints say so instead of failing
// obscurely, and the API key endpoint still returns the key in use.
func TestSettingsEndpointsWithoutBackend(t *testing.T) {
	h := newTestServer(t)
	if rec, body := get(t, h, "/api/v1/settings"); rec.Code != http.StatusNotImplemented || body["error"] == nil {
		t.Errorf("GET /api/v1/settings = %d %v", rec.Code, body)
	}
	if rec, body := get(t, h, "/api/v1/settings/apikey"); rec.Code != 200 || body["key"] != "key" {
		t.Errorf("GET /api/v1/settings/apikey = %d %v", rec.Code, body)
	}
}

type fakeSettings struct{ saveErr error }

func (f fakeSettings) Settings(context.Context) (*settings.Snapshot, error) {
	return &settings.Snapshot{Version: "v1", Config: json.RawMessage(`{}`)}, nil
}
func (f fakeSettings) SaveSettings(_ context.Context, doc []byte, ver string) (*settings.Result, error) {
	if f.saveErr != nil {
		return nil, f.saveErr
	}
	return &settings.Result{Version: "v2", Changes: []string{string(doc)}}, nil
}
func (f fakeSettings) RegenerateAPIKey(context.Context) (string, error) { return "", f.saveErr }

// DecodeSettingsEntity decodes without secrets: placeholders stay as they are.
func (f fakeSettings) DecodeSettingsEntity(_ context.Context, _ string, doc []byte, out any) error {
	n, err := settings.FromJSON(doc)
	if err != nil {
		return err
	}
	return n.Decode(out)
}

func TestPutSettingsStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		body string
		want int
	}{
		{nil, `{"version":"v1","config":{"dry_run":true}}`, 200},
		{nil, `{"version":"v1","config":[1]}`, 400},
		{settings.ErrConflict, `{"version":"v1","config":{}}`, 409},
		{settings.Invalid(errors.New("bad")), `{"version":"v1","config":{}}`, 400},
		{errors.New("disk full"), `{"version":"v1","config":{}}`, 500},
	} {
		cfg := &config.Config{}
		cfg.Server.APIKey = "key"
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		srv := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, fstest.MapFS{}, log, "dev")
		srv.SetSettings(fakeSettings{saveErr: c.err})
		req := httptest.NewRequest("PUT", "/api/v1/settings", strings.NewReader(c.body))
		req.Header.Set("X-Api-Key", "key")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("err %v, body %s: status %d, want %d (%s)", c.err, c.body, rec.Code, c.want, rec.Body)
		}
	}
}

func TestListCandidatesRejectsBadUnmatched(t *testing.T) {
	h := newTestServer(t)
	rec, body := get(t, h, "/api/v1/candidates?unmatched=maybe")
	if rec.Code != 400 || !strings.Contains(body["error"].(string), "unmatched") {
		t.Fatalf("got %d %v, want 400 naming unmatched", rec.Code, body)
	}
}
