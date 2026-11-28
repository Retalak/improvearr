package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/loginguard"
	"github.com/Retalak/improvearr/internal/settings"
	"github.com/Retalak/improvearr/internal/sources"
	"github.com/Retalak/improvearr/internal/tracearr"
)

// The Settings page's connection tests and quality profile lists. Both work
// on an entry as it is in the form, saved or not: the page sends the entry,
// and secrets it hasn't changed are taken from config.yml.

// entityRequest is {"type": …, "config": {…}}: an entry of the settings
// document and what it is (sonarr, radarr, download_client, prowlarr, tracearr).
type entityRequest struct {
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"`
}

const testTimeout = 15 * time.Second

func (s *Server) readEntity(w http.ResponseWriter, r *http.Request) (*entityRequest, bool) {
	if s.settings == nil {
		writeErr(w, http.StatusNotImplemented, errNoSettings)
		return nil, false
	}
	var req entityRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return nil, false
	}
	if len(req.Config) == 0 || req.Config[0] != '{' {
		writeErr(w, 400, errors.New(`"config" must be an object`))
		return nil, false
	}
	return &req, true
}

// arrClient builds a client for an instance entry.
func (s *Server) arrClient(ctx context.Context, req *entityRequest) (*arr.Client, error) {
	if req.Type != string(arr.Sonarr) && req.Type != string(arr.Radarr) {
		return nil, settings.Invalid(fmt.Errorf("type must be sonarr or radarr, got %q", req.Type))
	}
	var ic config.ArrInstance
	if err := s.settings.DecodeSettingsEntity(ctx, req.Type, req.Config, &ic); err != nil {
		return nil, err
	}
	if strings.TrimSpace(ic.URL) == "" || ic.APIKey == "" {
		return nil, settings.Invalid(errors.New("enter the URL and API key first"))
	}
	return arr.New(ic.Name, arr.Kind(req.Type), strings.TrimRight(strings.TrimSpace(ic.URL), "/"), ic.APIKey), nil
}

// testResult is a connection test's outcome. A failed test is still a 200:
// only a malformed request is an HTTP error.
type testResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// testConnection connects to the entry the way improvearr will, and reports
// what it found.
func (s *Server) testConnection(w http.ResponseWriter, r *http.Request) {
	req, ok := s.readEntity(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	switch req.Type {
	case "sonarr", "radarr", "download_client", "prowlarr", "tracearr":
	default:
		writeErr(w, 400, fmt.Errorf("type must be sonarr, radarr, download_client, prowlarr or tracearr, got %q", req.Type))
		return
	}
	msg, err := s.runTest(ctx, req)
	err = oneOff(err)
	switch {
	case err != nil:
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("no answer within %s", testTimeout)
		}
		writeJSON(w, 200, testResult{Message: err.Error()})
	default:
		writeJSON(w, 200, testResult{OK: true, Message: msg})
	}
}

func (s *Server) runTest(ctx context.Context, req *entityRequest) (string, error) {
	switch req.Type {
	case "sonarr", "radarr":
		c, err := s.arrClient(ctx, req)
		if err != nil {
			return "", err
		}
		st, err := c.Status(ctx)
		if err != nil {
			return "", err
		}
		want := "Sonarr"
		if req.Type == "radarr" {
			want = "Radarr"
		}
		if st.AppName != "" && !strings.EqualFold(st.AppName, want) {
			return "", fmt.Errorf("this is %s %s, not %s", st.AppName, st.Version, want)
		}
		return fmt.Sprintf("Connected to %s %s", want, st.Version), nil
	case "download_client":
		var dc config.DownloadClient
		if err := s.settings.DecodeSettingsEntity(ctx, req.Type, req.Config, &dc); err != nil {
			return "", err
		}
		if strings.TrimSpace(dc.URL) == "" {
			return "", settings.Invalid(errors.New("enter the URL first"))
		}
		dc.URL = strings.TrimSpace(dc.URL)
		c, err := download.New(dc)
		if err != nil {
			return "", err
		}
		if err := c.Ping(ctx); err != nil {
			return "", err
		}
		return "Connected", nil
	case "prowlarr":
		var pc config.Prowlarr
		if err := s.settings.DecodeSettingsEntity(ctx, req.Type, req.Config, &pc); err != nil {
			return "", err
		}
		if strings.TrimSpace(pc.URL) == "" || pc.APIKey == "" {
			return "", settings.Invalid(errors.New("enter the URL and API key first"))
		}
		pc.URL = strings.TrimSpace(pc.URL)
		// Only checks Prowlarr's own status: no indexer is queried.
		if err := sources.NewProwlarr(pc, nil, nil, s.log, nil).Ping(ctx); err != nil {
			return "", err
		}
		return "Connected (no indexers were queried)", nil
	case "tracearr":
		var tc config.Tracearr
		if err := s.settings.DecodeSettingsEntity(ctx, req.Type, req.Config, &tc); err != nil {
			return "", err
		}
		if strings.TrimSpace(tc.URL) == "" || tc.APIKey == "" {
			return "", settings.Invalid(errors.New("enter the URL and API key first"))
		}
		c := tracearr.New(strings.TrimRight(strings.TrimSpace(tc.URL), "/"), tc.APIKey, tc.ServerID, 0)
		if err := c.Ping(ctx); err != nil {
			return "", err
		}
		return "Connected", nil
	}
	return "", fmt.Errorf("unknown type %q", req.Type)
}

// oneOff drops the "not trying again" note from a rejected login: it is
// about the running clients, and a test's client is thrown away.
func oneOff(err error) error {
	if errors.Is(err, loginguard.ErrSuspended) {
		if cause := errors.Unwrap(err); cause != nil {
			return cause
		}
	}
	return err
}

// listProfiles returns an instance entry's quality profiles, for the
// quality_profiles rule.
func (s *Server) listProfiles(w http.ResponseWriter, r *http.Request) {
	req, ok := s.readEntity(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	c, err := s.arrClient(ctx, req)
	if err != nil {
		settingsErr(w, err)
		return
	}
	ps, err := c.QualityProfiles(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, oneOff(err))
		return
	}
	type profile struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	out := make([]profile, 0, len(ps))
	for _, p := range ps {
		out = append(out, profile{p.ID, p.Name})
	}
	writeJSON(w, 200, map[string]any{"profiles": out})
}
