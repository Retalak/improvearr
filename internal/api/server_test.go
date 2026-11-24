package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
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

func TestSetConfigChangesAPIKey(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ui := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	s := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, ui, log, "1")
	h := s.Handler()
	code := func(key string) int {
		req := httptest.NewRequest("GET", "/api/v1/config", nil)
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
