package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
)

// fakeArr answers like Sonarr (appName) for the key "good".
func fakeArr(t *testing.T, appName string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/system/status":
			_, _ = io.WriteString(w, `{"appName":"`+appName+`","version":"4.0.1"}`)
		case "/api/v3/qualityprofile":
			_, _ = io.WriteString(w, `[{"id":1,"name":"HD-1080p"},{"id":4,"name":"Ultra-HD"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, path, body string) (int, map[string]any) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Server.APIKey = "key"
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, engine.New(nil, nil, nil, nil, log), nil, nil, fstest.MapFS{}, log, "dev")
	s.SetSettings(fakeSettings{})
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("X-Api-Key", "key")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestSettingsTestConnection(t *testing.T) {
	sonarr := fakeArr(t, "Sonarr")
	for _, c := range []struct {
		name, body string
		ok         bool
		msg        string
	}{
		{"works", `{"type":"sonarr","config":{"name":"tv","url":"` + sonarr.URL + `/","api_key":"good"}}`, true, "Sonarr 4.0.1"},
		{"wrong key", `{"type":"sonarr","config":{"name":"tv","url":"` + sonarr.URL + `","api_key":"bad"}}`, false, "login failed"},
		{"wrong app", `{"type":"radarr","config":{"name":"tv","url":"` + sonarr.URL + `","api_key":"good"}}`, false, "not Radarr"},
		{"no key", `{"type":"sonarr","config":{"name":"tv","url":"` + sonarr.URL + `"}}`, false, "API key first"},
	} {
		code, body := post(t, "/api/v1/settings/test", c.body)
		msg, _ := body["message"].(string)
		if code != 200 || body["ok"] != c.ok || !strings.Contains(msg, c.msg) || strings.Contains(msg, "not trying again") {
			t.Errorf("%s: %d %v", c.name, code, body)
		}
	}
	if code, _ := post(t, "/api/v1/settings/test", `{"type":"plex","config":{}}`); code != 400 {
		t.Errorf("unknown type: %d, want 400", code)
	}
}

func TestSettingsProfiles(t *testing.T) {
	sonarr := fakeArr(t, "Sonarr")
	code, body := post(t, "/api/v1/settings/profiles", `{"type":"sonarr","config":{"url":"`+sonarr.URL+`","api_key":"good"}}`)
	ps, _ := body["profiles"].([]any)
	if code != 200 || len(ps) != 2 || ps[1].(map[string]any)["name"] != "Ultra-HD" {
		t.Fatalf("profiles = %d %v", code, body)
	}
	if code, _ := post(t, "/api/v1/settings/profiles", `{"type":"sonarr","config":{"url":"`+sonarr.URL+`","api_key":"bad"}}`); code != http.StatusBadGateway {
		t.Errorf("bad key: %d, want 502", code)
	}
}
