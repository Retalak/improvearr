package engine

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/tracearr"
)

// fakeSonarr serves one series with one episode whose file is WEBDL-720p, score 0.
type fakeSonarr struct {
	mu     sync.Mutex
	pushed []string
}

func (f *fakeSonarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v3/parse":
		title := r.URL.Query().Get("title")
		qid, qname, score := 5, "WEBDL-720p", 0
		if strings.Contains(title, "1080p") {
			qid, qname = 3, "WEBDL-1080p"
		}
		if strings.Contains(title, "GOOD") {
			score = 50
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"title":             title,
			"parsedEpisodeInfo": map[string]any{"quality": map[string]any{"quality": map[string]any{"id": qid, "name": qname}, "revision": map[string]any{"version": 1}}},
			"series":            map[string]any{"id": 1, "title": "Show", "tvdbId": 42, "qualityProfileId": 1},
			"episodes":          []any{map[string]any{"id": 10, "seasonNumber": 1, "episodeNumber": 2, "hasFile": true, "episodeFileId": 100}},
			"customFormatScore": score,
		})
	case r.URL.Path == "/api/v3/episodefile/100":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 100, "quality": map[string]any{"quality": map[string]any{"id": 5, "name": "WEBDL-720p"}, "revision": map[string]any{"version": 1}}, "customFormatScore": 0})
	case r.URL.Path == "/api/v3/qualityprofile/1":
		_ = json.NewEncoder(w).Encode(testProfile())
	case r.URL.Path == "/api/v3/release/push":
		var body arr.PushRelease
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		f.mu.Lock()
		f.pushed = append(f.pushed, body.Title)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`[{"approved":true,"rejections":[]}]`))
	default:
		http.NotFound(w, r)
	}
}

func setup(t *testing.T, rules config.Rules, tr *tracearr.Client) (*Engine, *fakeSonarr, *time.Time) {
	t.Helper()
	fs := &fakeSonarr{}
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if rules.Missing == "" {
		rules.Missing = "passthrough"
	}
	if rules.Playback.Scope == "" {
		rules.Playback.Scope = "item"
	}
	inst := &Instance{
		Config: config.ArrInstance{Name: "sonarr", Rules: rules},
		Client: arr.New("sonarr", arr.Sonarr, srv.URL, "k"),
	}
	e := New(st, []*Instance{inst}, tr, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	return e, fs, &now
}

func submit(t *testing.T, e *Engine, title string) *store.Candidate {
	t.Helper()
	c, err := e.Submit(context.Background(), "sonarr", Release{Title: title, DownloadURL: "http://x/" + title, Indexer: "idx"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDelayPicksBestRelease(t *testing.T) {
	ctx := context.Background()
	e, fs, now := setup(t, config.Rules{Delay: config.Duration(2 * time.Hour)}, nil)

	if c := submit(t, e, "Show.S01E02.1080p.WEB-DL"); c.Status != store.StatusHeld {
		t.Fatalf("1080p should be held, got %s (%s)", c.Status, c.Reason)
	}
	if c := submit(t, e, "Show.S01E02.720p.WEB-DL"); c.Status != store.StatusRejected {
		t.Fatalf("same 720p should be rejected, got %s", c.Status)
	}

	*now = now.Add(time.Hour)
	submit(t, e, "Show.S01E02.1080p.WEB-DL.GOOD") // better, joins the existing hold
	e.Tick(ctx)
	if len(fs.pushed) != 0 {
		t.Fatal("nothing should be pushed before the delay elapses")
	}

	*now = now.Add(61 * time.Minute)
	e.Tick(ctx)
	if len(fs.pushed) != 1 || fs.pushed[0] != "Show.S01E02.1080p.WEB-DL.GOOD" {
		t.Fatalf("expected the GOOD release to be pushed, got %v", fs.pushed)
	}
	held, _ := e.store.List(ctx, store.StatusSuperseded, 0)
	if len(held) != 1 {
		t.Fatalf("expected the other release superseded, got %d", len(held))
	}
}

func TestMaxUpgradesAndSchedule(t *testing.T) {
	ctx := context.Background()
	rules := config.Rules{
		MaxUpgrades: 1,
		Schedule:    config.Schedule{Timezone: "UTC", Windows: []config.Window{{Start: "02:00", End: "06:00"}}},
	}
	e, fs, now := setup(t, rules, nil)

	submit(t, e, "Show.S01E02.1080p.WEB-DL")
	e.Tick(ctx) // 12:00 is outside 02:00-06:00
	if len(fs.pushed) != 0 {
		t.Fatal("pushed outside schedule")
	}
	*now = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	e.Tick(ctx)
	if len(fs.pushed) != 1 {
		t.Fatalf("expected push inside schedule, got %v", fs.pushed)
	}
	// The fake still reports the old file, so this would be an upgrade again — but the limit is 1.
	if c := submit(t, e, "Show.S01E02.1080p.WEB-DL.GOOD"); c.Status != store.StatusRejected ||
		!strings.Contains(c.Reason, "limit") {
		t.Fatalf("expected upgrade limit rejection, got %s (%s)", c.Status, c.Reason)
	}
}

func TestPlaybackGate(t *testing.T) {
	ctx := context.Background()
	watching := true
	tsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer trr_pub_x" {
			http.Error(w, "no", 401)
			return
		}
		data := []any{}
		if watching {
			data = append(data, map[string]any{"username": "alice", "media_type": "episode", "show_title": "Show", "season_number": 1, "episode_number": 2})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer tsrv.Close()
	tr := tracearr.New(tsrv.URL, "trr_pub_x", "", 0)
	e, fs, _ := setup(t, config.Rules{Playback: config.Playback{Enabled: true, Scope: "item"}}, tr)

	c := submit(t, e, "Show.S01E02.1080p.WEB-DL")
	e.Tick(ctx)
	if len(fs.pushed) != 0 {
		t.Fatal("pushed while being watched")
	}
	got, _ := e.store.Get(ctx, c.ID)
	if !strings.Contains(got.Reason, "alice") {
		t.Fatalf("reason should mention the viewer, got %q", got.Reason)
	}
	watching = false
	e.Tick(ctx)
	if len(fs.pushed) != 1 {
		t.Fatal("expected push once playback stopped")
	}
}
