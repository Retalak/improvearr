package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/tracearr"
)

// fakeSonarr serves one series ("Show", id 1) with one episode (S01E02, id 10).
// Titles containing "1080p" parse as WEBDL-1080p, "GOOD" adds 50 to the score.
type fakeSonarr struct {
	mu        sync.Mutex
	pushed    []string
	imports   [][]arr.ImportFile
	fileID    int    // current episode file
	fileQual  string // its quality name
	rejection string // permanent rejection to return from the preview
	sample    bool   // the preview also lists an unflagged sample for the episode
	profile   *arr.QualityProfile
	removed   bool     // the series was deleted: its episodes 404
	down      bool     // every request fails with 500
	queue     []string // titles of the *arr's own queued downloads for the episode
	propers   string   // "Propers and Repacks" setting; "" means the default
	fileGroup string   // release group of the current file
}

func newFakeSonarr() *fakeSonarr {
	return &fakeSonarr{fileID: 100, fileQual: "WEBDL-720p", profile: testProfile()}
}

func qualityFor(title string) (int, string) {
	if strings.Contains(title, "1080p") {
		return 3, "WEBDL-1080p"
	}
	return 5, "WEBDL-720p"
}

// revisionFor gives titles containing "PROPER" or "REPACK" revision 2 (a
// proper/repack of the same quality).
func revisionFor(title string) int {
	if strings.Contains(title, "PROPER") || strings.Contains(title, "REPACK") {
		return 2
	}
	return 1
}

func qualityJSON(id int, name string, rev int) map[string]any {
	return map[string]any{"quality": map[string]any{"id": id, "name": name}, "revision": map[string]any{"version": rev}}
}

// releaseQualityJSON is qualityJSON for a release title, flagging a REPACK.
func releaseQualityJSON(title string) map[string]any {
	qid, qname := qualityFor(title)
	q := qualityJSON(qid, qname, revisionFor(title))
	q["revision"].(map[string]any)["isRepack"] = strings.Contains(title, "REPACK")
	return q
}

// groupFor is the release group after the last "-" in a title, if any.
func groupFor(title string) string {
	if i := strings.LastIndex(title, "-"); i >= 0 {
		return title[i+1:]
	}
	return ""
}

func scoreFor(title string) int {
	if strings.Contains(title, "GOOD") {
		return 50
	}
	return 0
}

func (f *fakeSonarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	if f.down {
		http.Error(w, "down", http.StatusInternalServerError)
		return
	}
	switch {
	case r.URL.Path == "/api/v3/episode/10" && !f.removed:
		_ = enc.Encode(map[string]any{"id": 10, "seasonNumber": 1, "episodeNumber": 2})
	case r.URL.Path == "/api/v3/system/status":
		_ = enc.Encode(map[string]any{"version": "4.0.0"})
	case r.URL.Path == "/api/v3/parse" && strings.Contains(r.URL.Query().Get("title"), "UNKNOWN"):
		// Matches nothing in the library.
		title := r.URL.Query().Get("title")
		qid, qname := qualityFor(title)
		_ = enc.Encode(map[string]any{"title": title,
			"parsedEpisodeInfo": map[string]any{"quality": qualityJSON(qid, qname, 1)}, "episodes": []any{}})
	case r.URL.Path == "/api/v3/parse":
		title := r.URL.Query().Get("title")
		_ = enc.Encode(map[string]any{
			"title":             title,
			"parsedEpisodeInfo": map[string]any{"quality": releaseQualityJSON(title), "releaseGroup": groupFor(title)},
			"series":            map[string]any{"id": 1, "title": "Show", "tvdbId": 42, "qualityProfileId": 1},
			"episodes":          []any{map[string]any{"id": 10, "seasonNumber": 1, "episodeNumber": 2, "hasFile": f.fileID != 0, "episodeFileId": f.fileID}},
			"customFormatScore": scoreFor(title),
		})
	case strings.HasPrefix(r.URL.Path, "/api/v3/episodefile/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/v3/episodefile/"))
		qid, _ := qualityFor(f.fileQual)
		_ = enc.Encode(map[string]any{"id": id, "quality": qualityJSON(qid, f.fileQual, 1), "customFormatScore": 0, "releaseGroup": f.fileGroup})
	case r.URL.Path == "/api/v3/episode":
		_ = enc.Encode([]any{map[string]any{"id": 10, "hasFile": f.fileID != 0, "episodeFileId": f.fileID}})
	case r.URL.Path == "/api/v3/queue/details":
		recs := []any{}
		if slices.Contains(r.URL.Query()["episodeIds"], "10") {
			for _, title := range f.queue {
				qid, qname := qualityFor(title)
				recs = append(recs, map[string]any{
					"episodeId": 10, "title": title, "quality": qualityJSON(qid, qname, revisionFor(title)),
					"customFormatScore": scoreFor(title), "trackedDownloadState": "downloading",
				})
			}
		}
		_ = enc.Encode(recs)
	case r.URL.Path == "/api/v3/config/mediamanagement":
		_ = enc.Encode(map[string]any{"downloadPropersAndRepacks": f.propers})
	case r.URL.Path == "/api/v3/qualityprofile/1":
		_ = enc.Encode(f.profile)
	case r.URL.Path == "/api/v3/release/push":
		var body arr.PushRelease
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		f.pushed = append(f.pushed, body.Title)
		_, _ = w.Write([]byte(`[{"approved":true,"rejections":[]}]`))
	case r.URL.Path == "/api/v3/manualimport":
		folder := r.URL.Query().Get("folder")
		name := filepath.Base(folder)
		qid, qname := qualityFor(name)
		rej := []any{}
		if f.rejection != "" {
			rej = append(rej, map[string]any{"reason": f.rejection, "type": "permanent"})
		}
		file := func(base string, size int64) map[string]any {
			return map[string]any{
				"path": folder + "/" + base, "name": base, "size": size, "series": map[string]any{"id": 1},
				"episodes": []any{map[string]any{"id": 10}}, "quality": qualityJSON(qid, qname, revisionFor(name)),
				"languages": []any{map[string]any{"id": 1, "name": "English"}}, "customFormatScore": scoreFor(name),
				"rejections": rej,
			}
		}
		items := []any{}
		if f.sample { // listed first so the guard, not the order, picks the full file
			items = append(items, file("ep.sample.mkv", 40<<20))
		}
		items = append(items, file("ep.mkv", 2<<30))
		_ = enc.Encode(items)
	case r.URL.Path == "/api/v3/command" && r.Method == http.MethodPost:
		var body struct {
			Files      []arr.ImportFile `json:"files"`
			ImportMode string           `json:"importMode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.imports = append(f.imports, body.Files)
		f.fileID++ // the import replaces the episode file
		_, f.fileQual = qualityFor(body.Files[0].FolderName)
		_ = enc.Encode(map[string]any{"id": 7, "status": "queued"})
	case r.URL.Path == "/api/v3/command/7":
		_ = enc.Encode(map[string]any{"id": 7, "status": "completed"})
	default:
		http.NotFound(w, r)
	}
}

// fakeClient is an in-memory download client.
type fakeClient struct {
	mu      sync.Mutex
	items   map[string]*download.Item
	removed []string
	pingErr error
	addErr  error
}

func (c *fakeClient) Name() string     { return "qbit" }
func (c *fakeClient) Protocol() string { return "torrent" }
func (c *fakeClient) Add(_ context.Context, r download.Release) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.addErr != nil {
		return "", c.addErr
	}
	id := "hash-" + r.Title
	c.items[id] = &download.Item{ID: id, State: download.StateDownloading, ContentPath: "/downloads/improvearr/" + r.Title}
	return id, nil
}
func (c *fakeClient) Status(_ context.Context, id string) (*download.Item, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if it, ok := c.items[id]; ok {
		cp := *it
		return &cp, nil
	}
	return nil, nil
}
func (c *fakeClient) Remove(_ context.Context, id string, _ bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, id)
	c.removed = append(c.removed, id)
	return nil
}
func (c *fakeClient) Ping(context.Context) error { c.mu.Lock(); defer c.mu.Unlock(); return c.pingErr }
func (c *fakeClient) MapPath(p, _ string) string {
	return strings.Replace(p, "/downloads", "/data/downloads", 1)
}
func (c *fakeClient) finishAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, it := range c.items {
		it.State, it.Progress = download.StateCompleted, 1
	}
}

type harness struct {
	e      *Engine
	sonarr *fakeSonarr
	client *fakeClient
	now    *time.Time
}

func setup(t *testing.T, mode string, rules config.Rules, tr *tracearr.Client) *harness {
	t.Helper()
	fs := newFakeSonarr()
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if rules.Missing == "" {
		rules.Missing = "ignore"
	}
	if rules.Playback.Scope == "" {
		rules.Playback.Scope = "item"
	}
	if rules.Schedule.Gate == "" {
		rules.Schedule.Gate = "import"
	}
	inst := &Instance{
		Config: config.ArrInstance{Name: "sonarr", Mode: mode, ImportMode: "auto", Rules: rules},
		Client: arr.New("sonarr", arr.Sonarr, srv.URL, "k"),
	}
	fc := &fakeClient{items: map[string]*download.Item{}}
	e := New(st, []*Instance{inst}, []download.Client{fc}, tr, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	return &harness{e: e, sonarr: fs, client: fc, now: &now}
}

func (h *harness) submit(t *testing.T, title string) *store.Candidate {
	t.Helper()
	c, err := h.e.Submit(context.Background(), "sonarr", Release{Title: title, DownloadURL: "http://x/" + title, Indexer: "idx"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (h *harness) get(t *testing.T, id int64) *store.Candidate {
	t.Helper()
	c, err := h.e.store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func tracearrServer(t *testing.T, watching *bool) *tracearr.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer trr_pub_x" {
			http.Error(w, "no", 401)
			return
		}
		data := []any{}
		if *watching {
			data = append(data, map[string]any{"username": "alice", "media_type": "episode", "show_title": "Show", "season_number": 1, "episode_number": 2})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return tracearr.New(srv.URL, "trr_pub_x", "", 0)
}

// ---- import mode ----

func TestImportModeFullLifecycle(t *testing.T) {
	ctx := context.Background()
	watching := true
	h := setup(t, "import", config.Rules{
		Delay:    config.Duration(time.Hour),
		Playback: config.Playback{Enabled: true, Scope: "item"},
	}, tracearrServer(t, &watching))
	h.sonarr.profile.UpgradeAllowed = false // the whole point of import mode

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if c.Status != store.StatusHeld {
		t.Fatalf("should be held with upgrades disabled in the profile, got %s (%s)", c.Status, c.Reason)
	}
	*h.now = h.now.Add(2 * time.Hour)
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloading || got.DownloadID == "" {
		t.Fatalf("expected downloading, got %s (%s)", got.Status, got.Reason)
	}

	h.client.finishAll()
	h.e.Tick(ctx) // completes, but alice is watching S01E02
	got := h.get(t, c.ID)
	if got.Status != store.StatusDownloaded || !strings.Contains(got.Reason, "alice") {
		t.Fatalf("expected downloaded and waiting on playback, got %s (%s)", got.Status, got.Reason)
	}
	if got.DownloadPath != "/data/downloads/improvearr/Show.S01E02.1080p.WEB-DL" {
		t.Fatalf("path mapping not applied: %s", got.DownloadPath)
	}
	if len(h.sonarr.imports) != 0 {
		t.Fatal("imported while being watched")
	}

	watching = false
	h.e.Tick(ctx) // starts the import and sees it complete
	got = h.get(t, c.ID)
	if got.Status != store.StatusImported {
		t.Fatalf("expected imported, got %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.imports) != 1 || h.sonarr.imports[0][0].FolderName != "Show.S01E02.1080p.WEB-DL" ||
		h.sonarr.imports[0][0].SeriesID != 1 || h.sonarr.imports[0][0].EpisodeIDs[0] != 10 {
		t.Fatalf("unexpected import command: %+v", h.sonarr.imports)
	}
	if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", 10, false); n != 1 {
		t.Fatalf("expected 1 recorded upgrade, got %d", n)
	}
	if len(h.client.removed) != 0 {
		t.Fatal("torrent should keep seeding after a copy import")
	}
	if len(h.sonarr.pushed) != 0 {
		t.Fatal("import mode must not use release/push")
	}
}

// A sample the *arr did not flag is skipped in favour of the full file for the
// same episode, and only one file is sent to the import.
func TestImportSkipsUnflaggedSample(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	h.sonarr.sample = true

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	h.client.finishAll()
	h.e.Tick(ctx)
	if len(h.sonarr.imports) != 1 || len(h.sonarr.imports[0]) != 1 ||
		filepath.Base(h.sonarr.imports[0][0].Path) != "ep.mkv" {
		t.Fatalf("expected only ep.mkv imported, got %+v", h.sonarr.imports)
	}
	got := h.get(t, c.ID)
	if !strings.Contains(got.ImportPlan, "ep.sample.mkv: smaller duplicate of ep.mkv") {
		t.Fatalf("expected the sample recorded as skipped, got plan %s", got.ImportPlan)
	}
}

func TestImportModeRejectedByPreview(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	h.sonarr.rejection = "Sample"

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	h.client.finishAll()
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	if got.Status != store.StatusRejected || !strings.Contains(got.Reason, "Sample") {
		t.Fatalf("expected rejection from preview, got %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.imports) != 0 || len(h.client.removed) != 0 {
		t.Fatalf("expected no import and the torrent kept seeding (imports=%d removed=%d)", len(h.sonarr.imports), len(h.client.removed))
	}
}

func TestImportScheduleAndForce(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{
		Schedule: config.Schedule{Gate: "import", Timezone: "UTC", Windows: []config.Window{{Start: "02:00", End: "06:00"}}},
	}, nil)
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx) // gate is import-only, so the download starts at 12:00
	h.client.finishAll()
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloaded || !strings.Contains(got.Reason, "schedule") {
		t.Fatalf("expected download done but import waiting on schedule, got %s (%s)", got.Status, got.Reason)
	}
	if _, err := h.e.Force(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.get(t, c.ID); got.Status != store.StatusImported {
		t.Fatalf("force should import immediately, got %s (%s)", got.Status, got.Reason)
	}
}

func TestBusyGroupWaits(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	first := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx) // downloading
	second := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD")
	h.e.Tick(ctx)
	if got := h.get(t, second.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "in flight") {
		t.Fatalf("second release should wait for the first, got %s (%s)", got.Status, got.Reason)
	}
	h.client.finishAll()
	h.e.Tick(ctx) // first imports; second is then re-evaluated against the new 1080p file and grabbed
	if got := h.get(t, first.ID); got.Status != store.StatusImported {
		t.Fatalf("first should be imported, got %s (%s)", got.Status, got.Reason)
	}
	if got := h.get(t, second.ID); got.Status != store.StatusDownloading {
		t.Fatalf("GOOD (+50 score) should now be downloading, got %s (%s)", got.Status, got.Reason)
	}
}

// ---- push mode ----

func TestPushDelayPicksBestRelease(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "push", config.Rules{Delay: config.Duration(2 * time.Hour)}, nil)
	h.sonarr.profile.UpgradeAllowed = true

	if c := h.submit(t, "Show.S01E02.1080p.WEB-DL"); c.Status != store.StatusHeld {
		t.Fatalf("1080p should be held, got %s (%s)", c.Status, c.Reason)
	}
	if c := h.submit(t, "Show.S01E02.720p.WEB-DL"); c.Status != store.StatusRejected {
		t.Fatalf("same 720p should be rejected, got %s", c.Status)
	}
	*h.now = h.now.Add(time.Hour)
	h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD") // better, joins the existing hold
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 0 {
		t.Fatal("nothing should be pushed before the delay elapses")
	}
	*h.now = h.now.Add(61 * time.Minute)
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 1 || h.sonarr.pushed[0] != "Show.S01E02.1080p.WEB-DL.GOOD" {
		t.Fatalf("expected the GOOD release to be pushed, got %v", h.sonarr.pushed)
	}
	sup, _ := h.e.store.List(ctx, []store.Status{store.StatusSuperseded}, 0)
	if len(sup) != 1 {
		t.Fatalf("expected the other release superseded, got %d", len(sup))
	}
}

func TestPushMaxUpgradesAndSchedule(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "push", config.Rules{
		MaxUpgrades: 1,
		Schedule:    config.Schedule{Gate: "import", Timezone: "UTC", Windows: []config.Window{{Start: "02:00", End: "06:00"}}},
	}, nil)
	h.sonarr.profile.UpgradeAllowed = true

	h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx) // 12:00 is outside 02:00-06:00
	if len(h.sonarr.pushed) != 0 {
		t.Fatal("pushed outside schedule")
	}
	*h.now = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 1 {
		t.Fatalf("expected push inside schedule, got %v", h.sonarr.pushed)
	}
	// The fake still reports the old file, so this is an upgrade again, but the limit is 1.
	if c := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD"); c.Status != store.StatusRejected ||
		!strings.Contains(c.Reason, "limit") {
		t.Fatalf("expected upgrade limit rejection, got %s (%s)", c.Status, c.Reason)
	}
}

func TestRepacksBypassMaxUpgrades(t *testing.T) {
	for _, bypass := range []bool{false, true} {
		t.Run(fmt.Sprint("bypass=", bypass), func(t *testing.T) {
			ctx := context.Background()
			h := setup(t, "push", config.Rules{MaxUpgrades: 1, RepacksBypassMaxUpgrades: bypass}, nil)
			h.sonarr.profile.UpgradeAllowed = true

			// The fake keeps reporting the 720p file, so a 720p PROPER is always a repack of it.
			const repack = "Show.S01E02.720p.WEB-DL.PROPER"
			if !bypass {
				h.submit(t, "Show.S01E02.1080p.WEB-DL")
				h.e.Tick(ctx)
				if c := h.submit(t, repack); c.Status != store.StatusRejected || !strings.Contains(c.Reason, "limit") {
					t.Fatalf("expected upgrade limit rejection, got %s (%s)", c.Status, c.Reason)
				}
				return
			}
			// Repacks get through at the limit and don't use it up.
			for _, title := range []string{repack, "Show.S01E02.1080p.WEB-DL", repack + ".2"} {
				if c := h.submit(t, title); c.Status != store.StatusHeld {
					t.Fatalf("%s: expected held, got %s (%s)", title, c.Status, c.Reason)
				}
				h.e.Tick(ctx)
			}
			if len(h.sonarr.pushed) != 3 {
				t.Fatalf("expected 3 pushes, got %v", h.sonarr.pushed)
			}
			if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", 10, true); n != 1 {
				t.Fatalf("expected 1 counted upgrade, got %d", n)
			}
			// Other upgrades are still limited.
			if c := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD"); c.Status != store.StatusRejected ||
				!strings.Contains(c.Reason, "limit reached (1/1)") {
				t.Fatalf("expected upgrade limit rejection, got %s (%s)", c.Status, c.Reason)
			}
		})
	}
}

func TestRepacksSkipDelay(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "push", config.Rules{Delay: config.Duration(time.Hour), RepacksSkipDelay: true}, nil)
	h.sonarr.profile.UpgradeAllowed = true

	up := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if up.SkipDelay || !up.HoldUntil.Equal(h.now.Add(time.Hour)) {
		t.Fatalf("a quality upgrade should wait out the delay, got %+v", up)
	}
	// The fake reports a 720p file, so a 720p PROPER is a repack of it.
	rp := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER")
	if rp.Status != store.StatusHeld || !rp.SkipDelay || !rp.HoldUntil.Equal(*h.now) {
		t.Fatalf("expected the repack due now, got %s skip=%v until=%s", rp.Status, rp.SkipDelay, rp.HoldUntil)
	}
	h.e.Tick(ctx)
	if got := h.get(t, rp.ID); got.Status != store.StatusPushed {
		t.Fatalf("repack should be pushed at once, got %s (%s)", got.Status, got.Reason)
	}
	if got := h.get(t, up.ID); got.Status != store.StatusHeld {
		t.Fatalf("the upgrade still waiting out its delay should stay held, got %s (%s)", got.Status, got.Reason)
	}

	// Later releases still join the original delay timer.
	*h.now = h.now.Add(10 * time.Minute)
	good := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD")
	if !good.HoldUntil.Equal(up.HoldUntil) {
		t.Fatalf("expected to join the existing hold until %s, got %s", up.HoldUntil, good.HoldUntil)
	}
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 1 {
		t.Fatalf("nothing else should be pushed before the delay, got %v", h.sonarr.pushed)
	}
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.get(t, good.ID); got.Status != store.StatusPushed {
		t.Fatalf("best upgrade should be pushed after the delay, got %s (%s)", got.Status, got.Reason)
	}
	if got := h.get(t, up.ID); got.Status != store.StatusSuperseded {
		t.Fatalf("expected superseded, got %s (%s)", got.Status, got.Reason)
	}
}

func TestRepacksSkipDelayOff(t *testing.T) {
	h := setup(t, "push", config.Rules{Delay: config.Duration(time.Hour)}, nil)
	h.sonarr.profile.UpgradeAllowed = true
	rp := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER")
	h.e.Tick(context.Background())
	if rp.SkipDelay || len(h.sonarr.pushed) != 0 {
		t.Fatalf("without repacks_skip_delay a repack waits for the delay (pushed %v)", h.sonarr.pushed)
	}
}

func TestRepacksSkipDelayRespectsGates(t *testing.T) {
	ctx := context.Background()
	watching := true
	h := setup(t, "push", config.Rules{
		Delay:            config.Duration(time.Hour),
		RepacksSkipDelay: true,
		Schedule:         config.Schedule{Gate: "import", Timezone: "UTC", Windows: []config.Window{{Start: "02:00", End: "06:00"}}},
		Playback:         config.Playback{Enabled: true, Scope: "item"},
	}, tracearrServer(t, &watching))
	h.sonarr.profile.UpgradeAllowed = true

	rp := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER") // 12:00, outside the window
	h.e.Tick(ctx)
	if got := h.get(t, rp.ID); len(h.sonarr.pushed) != 0 || !strings.Contains(got.Reason, "schedule") {
		t.Fatalf("expected to wait for the schedule, got %s (%s)", got.Status, got.Reason)
	}
	*h.now = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	h.e.Tick(ctx)
	if got := h.get(t, rp.ID); len(h.sonarr.pushed) != 0 || !strings.Contains(got.Reason, "alice") {
		t.Fatalf("expected to wait for playback, got %s (%s)", got.Status, got.Reason)
	}
	watching = false
	h.e.Tick(ctx)
	if got := h.get(t, rp.ID); got.Status != store.StatusPushed {
		t.Fatalf("expected pushed once the gates allow it, got %s (%s)", got.Status, got.Reason)
	}
}

func TestRepacksSkipDelayImportMode(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{Delay: config.Duration(time.Hour), RepacksSkipDelay: true}, nil)
	rp := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER")
	h.e.Tick(ctx)
	if got := h.get(t, rp.ID); got.Status != store.StatusDownloading {
		t.Fatalf("expected the repack downloading at once, got %s (%s)", got.Status, got.Reason)
	}
}

func TestImportRepackNotCounted(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{MaxUpgrades: 1, RepacksBypassMaxUpgrades: true}, nil)

	c := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER")
	h.e.Tick(ctx) // starts the download
	h.client.finishAll()
	h.e.Tick(ctx) // imports it
	if got := h.get(t, c.ID); got.Status != store.StatusImported {
		t.Fatalf("expected imported, got %s (%s)", got.Status, got.Reason)
	}
	if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", 10, false); n != 1 {
		t.Fatalf("expected the repack recorded, got %d", n)
	}
	if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", 10, true); n != 0 {
		t.Fatalf("the repack should not count toward max_upgrades, got %d", n)
	}
	if c := h.submit(t, "Show.S01E02.1080p.WEB-DL"); c.Status != store.StatusHeld {
		t.Fatalf("a quality upgrade should still be allowed, got %s (%s)", c.Status, c.Reason)
	}
}

func TestPushPlaybackGate(t *testing.T) {
	ctx := context.Background()
	watching := true
	h := setup(t, "push", config.Rules{Playback: config.Playback{Enabled: true, Scope: "item"}}, tracearrServer(t, &watching))
	h.sonarr.profile.UpgradeAllowed = true

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 0 {
		t.Fatal("pushed while being watched")
	}
	if got := h.get(t, c.ID); !strings.Contains(got.Reason, "alice") {
		t.Fatalf("reason should mention the viewer, got %q", got.Reason)
	}
	watching = false
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 1 {
		t.Fatal("expected push once playback stopped")
	}
}

// ---- dry run ----

func TestDryRunHoldsIndefinitely(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{Delay: config.Duration(time.Hour), MaxHold: config.Duration(time.Hour)}, nil)
	inst := h.e.c().instances["sonarr"]
	inst.Config.DryRun = true

	worse := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	best := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD")
	for i := 0; i < 3; i++ {
		*h.now = h.now.Add(24 * time.Hour) // far past delay + max_hold
		h.e.Tick(ctx)
	}
	if len(h.client.items) != 0 || len(h.sonarr.pushed) != 0 || len(h.sonarr.imports) != 0 {
		t.Fatal("dry run must not download, push or import")
	}
	if got := h.get(t, best.ID); got.Status != store.StatusHeld || got.Reason != "dry run: would download via qbit" {
		t.Fatalf("best release: got %s (%q)", got.Status, got.Reason)
	}
	if got := h.get(t, worse.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "better release") {
		t.Fatalf("other release: got %s (%q)", got.Status, got.Reason)
	}

	// Turning dry run off lets holds proceed (max_hold 0 here, so nothing expires).
	inst.Config.DryRun = false
	inst.Config.Rules.MaxHold = 0
	h.e.Tick(ctx)
	if got := h.get(t, best.ID); got.Status != store.StatusDownloading {
		t.Fatalf("after disabling dry run the best release should download, got %s (%s)", got.Status, got.Reason)
	}
}

func TestDryRunPushModeRespectsGates(t *testing.T) {
	ctx := context.Background()
	watching := true
	h := setup(t, "push", config.Rules{Playback: config.Playback{Enabled: true, Scope: "item"}}, tracearrServer(t, &watching))
	h.sonarr.profile.UpgradeAllowed = true
	h.e.c().instances["sonarr"].Config.DryRun = true

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); !strings.Contains(got.Reason, "alice") {
		t.Fatalf("gates should still be reported in dry run, got %q", got.Reason)
	}
	watching = false
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusHeld || got.Reason != "dry run: would push to sonarr" || len(h.sonarr.pushed) != 0 {
		t.Fatalf("expected a dry-run push note and no push, got %s (%q), pushed=%v", got.Status, got.Reason, h.sonarr.pushed)
	}
}

func TestDryRunDoesNotImportOrRemove(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx) // download started before dry run was turned on
	h.e.c().instances["sonarr"].Config.DryRun = true
	h.client.finishAll()
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	if got.Status != store.StatusDownloaded || !strings.HasPrefix(got.Reason, "dry run: would import 1 file(s) into sonarr") {
		t.Fatalf("got %s (%q)", got.Status, got.Reason)
	}
	if len(h.sonarr.imports) != 0 {
		t.Fatal("dry run must not import")
	}
	if err := h.e.Reject(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if len(h.client.removed) != 0 {
		t.Fatal("dry run must not remove downloads")
	}
}

func TestDryRunManualOverride(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	h.e.c().instances["sonarr"].Config.DryRun = true

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusHeld || len(h.client.items) != 0 {
		t.Fatalf("automatic processing must stay dry, got %s (%s)", got.Status, got.Reason)
	}

	// Grab now: really downloads, but only that step.
	if _, err := h.e.Force(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.get(t, c.ID); got.Status != store.StatusDownloading || !got.Manual || len(h.client.items) != 1 {
		t.Fatalf("Grab now should download in dry run, got %s manual=%v", got.Status, got.Manual)
	}
	h.client.finishAll()
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloaded || !strings.HasPrefix(got.Reason, "dry run: would import") {
		t.Fatalf("a manual grab should still wait for Import now, got %s (%q)", got.Status, got.Reason)
	}
	if len(h.sonarr.imports) != 0 {
		t.Fatal("imported without Import now")
	}

	// Import now: really imports.
	if _, err := h.e.Force(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.get(t, c.ID); got.Status != store.StatusImported || len(h.sonarr.imports) != 1 {
		t.Fatalf("Import now should import in dry run, got %s (%s)", got.Status, got.Reason)
	}
}

func TestDryRunManualRejectRemovesDownload(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{RejectAction: config.RejectDelete}, nil)
	h.e.c().instances["sonarr"].Config.DryRun = true
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if _, err := h.e.Force(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.e.Reject(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if len(h.client.removed) != 1 {
		t.Fatal("rejecting a manually grabbed download should remove it, even in dry run")
	}
}

func TestRejectAction(t *testing.T) {
	for _, tc := range []struct {
		action  string
		removed int
	}{
		{"", 0},
		{config.RejectKeep, 0},
		{config.RejectDelete, 1},
	} {
		name := tc.action
		if name == "" {
			name = "default" // an empty name becomes "#00", and "#" cuts the sqlite file: URI short
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h := setup(t, "import", config.Rules{RejectAction: tc.action}, nil)
			c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
			h.e.Tick(ctx)
			if got := h.get(t, c.ID); got.Status != store.StatusDownloading {
				t.Fatalf("expected downloading, got %s (%s)", got.Status, got.Reason)
			}
			if err := h.e.Reject(ctx, c.ID); err != nil {
				t.Fatal(err)
			}
			if got := h.get(t, c.ID); got.Status != store.StatusRejected {
				t.Fatalf("expected rejected, got %s (%s)", got.Status, got.Reason)
			}
			if len(h.client.removed) != tc.removed {
				t.Fatalf("reject_action %q: removed %v, want %d removal(s)", tc.action, h.client.removed, tc.removed)
			}
		})
	}
}

// A torrent the client reports as errored stays in the client and is waited on.
func TestTorrentErrorKeepsWaiting(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{DownloadTimeout: config.Duration(time.Hour), TorrentTimeoutAction: config.TimeoutNone}, nil)
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	h.client.mu.Lock()
	h.client.items[got.DownloadID].State = download.StateFailed
	h.client.items[got.DownloadID].Message = "qbittorrent reports state error"
	h.client.mu.Unlock()
	*h.now = h.now.Add(2 * time.Hour) // past download_timeout, kept by torrent_timeout_action
	h.e.Tick(ctx)
	got = h.get(t, c.ID)
	if got.Status != store.StatusDownloading || !strings.Contains(got.Reason, "state error") || len(h.client.removed) != 0 {
		t.Fatalf("expected the errored torrent to be kept and waited on, got %s (%s), removed %v", got.Status, got.Reason, h.client.removed)
	}
	if _, blocked, _ := h.e.store.Blocked(ctx, "sonarr", c.Title); blocked {
		t.Fatal("errored torrent should not be blocklisted")
	}
	h.client.finishAll() // the error cleared
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusImported {
		t.Fatalf("recovered torrent should import, got %s (%s)", got.Status, got.Reason)
	}
}

// The activity log gets one line per real event, not one per evaluated release or per tick.
func TestActivityLog(t *testing.T) {
	ctx := context.Background()
	watching := true
	h := setup(t, "import", config.Rules{
		Delay:    config.Duration(time.Hour),
		Playback: config.Playback{Enabled: true, Scope: "item"},
	}, tracearrServer(t, &watching))
	act, err := activity.Open(activity.Options{Path: filepath.Join(t.TempDir(), "activity.log")})
	if err != nil {
		t.Fatal(err)
	}
	defer act.Close()
	h.e.SetActivity(act)

	h.submit(t, "Show.S01E02.720p.WEB-DL") // same quality: rejected, not logged
	h.submit(t, "Show.S01E02.1080p.WEB-DL")
	*h.now = h.now.Add(2 * time.Hour)
	h.e.Tick(ctx)
	h.client.finishAll()
	for range 3 { // waiting on playback for several ticks: logged once (download finished)
		h.e.Tick(ctx)
	}
	watching = false
	h.e.Tick(ctx)

	var got []string
	for _, e := range act.Recent(0) {
		got = append(got, string(e.Category)+" "+e.Message)
	}
	want := []string{"QUEUED", "ACTIVE", "ACTIVE", "ACTIVE", "UPGRADED"}
	if len(got) != len(want) {
		t.Fatalf("want %d entries, got:\n%s", len(want), strings.Join(got, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w+" sonarr: Show S01E02 — Show.S01E02.1080p.WEB-DL") {
			t.Fatalf("entry %d: want %s, got:\n%s", i, w, strings.Join(got, "\n"))
		}
	}
}

// Connection failures are logged on every check, even with nothing in flight.
// A rejected login is logged once, and the client stops trying until it is
// rebuilt (a config change or a restart).
func TestCheckConnectionsLogsFailures(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	act, err := activity.Open(activity.Options{Path: filepath.Join(t.TempDir(), "activity.log")})
	if err != nil {
		t.Fatal(err)
	}
	defer act.Close()
	h.e.SetActivity(act)

	// A Radarr that rejects the API key, and a Tracearr nobody is listening on.
	var radarrHits atomic.Int32
	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		radarrHits.Add(1)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	}))
	defer radarr.Close()
	h.e.c().instances["radarr"] = &Instance{Config: config.ArrInstance{Name: "radarr"}, Client: arr.New("radarr", arr.Radarr, radarr.URL, "bad")}
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	h.e.c().tracearr = tracearr.New(down.URL, "trr_pub_x", "", 0)
	h.client.pingErr = errors.New("qbittorrent login failed (check the username and password): 200 OK Fails.")

	lines := func() []string {
		var out []string
		for _, e := range act.Recent(0) {
			out = append(out, string(e.Category)+" "+e.Message)
		}
		return out
	}
	h.e.CheckConnections(ctx)
	got := lines()
	want := []string{ // services are checked in name order
		"ERROR cannot connect to Tracearr: ",
		"ERROR login to qbit (download client) failed: qbittorrent login failed",
		"ERROR login to radarr (radarr) failed: radarr GET /api/v3/system/status: 401 Unauthorized: login failed, check the api_key; not trying again until",
		"INFO connected to sonarr (sonarr)",
	}
	if len(got) != len(want) {
		t.Fatalf("got:\n%s", strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Fatalf("line %d: want prefix %q, got:\n%s", i, want[i], strings.Join(got, "\n"))
		}
	}

	// Tracearr still down: logged again. qbit back: logged as recovered.
	// Radarr's key was rejected: not contacted or logged again.
	h.client.pingErr = nil
	h.e.CheckConnections(ctx)
	got = lines()[len(want):]
	if len(got) != 2 || !strings.HasPrefix(got[0], "ERROR cannot connect to Tracearr") ||
		got[1] != "INFO connected to qbit (download client) again" {
		t.Fatalf("second check:\n%s", strings.Join(got, "\n"))
	}
	if n := radarrHits.Load(); n != 1 {
		t.Fatalf("radarr contacted %d times, want 1", n)
	}

	// A config reload with a different key builds a new client, which tries
	// again; still rejected, so it is logged again.
	h.e.c().instances["radarr"] = &Instance{Config: config.ArrInstance{Name: "radarr"}, Client: arr.New("radarr", arr.Radarr, radarr.URL, "still-bad")}
	h.e.CheckConnections(ctx)
	got = lines()[len(want)+2:]
	if len(got) != 2 || !strings.HasPrefix(got[1], "ERROR login to radarr") {
		t.Fatalf("third check:\n%s", strings.Join(got, "\n"))
	}
	if n := radarrHits.Load(); n != 2 {
		t.Fatalf("radarr contacted %d times, want 2", n)
	}
}

func TestPurgeOldRunsHourly(t *testing.T) {
	h := setup(t, "push", config.Rules{}, nil)
	ctx := context.Background()
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL-GRP")
	if err := h.e.store.SetStatus(ctx, c.ID, store.StatusRejected, "test"); err != nil {
		t.Fatal(err)
	}
	gone := func() bool {
		_, err := h.e.store.Get(ctx, c.ID)
		return err != nil
	}

	// SetStatus stamps the real clock, so set the engine clock relative to it.
	*h.now = time.Now().Add(Retention - 10*time.Minute)
	h.e.PurgeOld(ctx) // first run: not old enough yet, kept
	if gone() {
		t.Fatal("release younger than Retention was purged")
	}
	*h.now = h.now.Add(20 * time.Minute)
	h.e.PurgeOld(ctx) // now old enough, but within purgeEvery of the last run: skipped
	if gone() {
		t.Fatal("purge ran again before purgeEvery elapsed")
	}
	*h.now = h.now.Add(purgeEvery)
	h.e.PurgeOld(ctx)
	if !gone() {
		t.Fatal("release decided more than Retention ago was not purged")
	}
}

func TestPurgeOldUnmatched(t *testing.T) {
	h := setup(t, "push", config.Rules{}, nil)
	ctx := context.Background()
	unmatched := h.submit(t, "Other.Show.S01E01.1080p.WEB-DL-UNKNOWN")
	if unmatched.Status != store.StatusRejected || !unmatched.Unmatched {
		t.Fatalf("got %s unmatched=%v (%s), want an unmatched rejection", unmatched.Status, unmatched.Unmatched, unmatched.Reason)
	}
	matched := h.submit(t, "Show.S01E02.1080p.WEB-DL-GRP")
	if matched.Unmatched {
		t.Fatal("matched release flagged as unmatched")
	}
	if err := h.e.store.SetStatus(ctx, matched.ID, store.StatusRejected, "test"); err != nil {
		t.Fatal(err)
	}
	exists := func(id int64) bool {
		_, err := h.e.store.Get(ctx, id)
		return err == nil
	}

	*h.now = time.Now().Add(UnmatchedRetention + time.Hour)
	h.e.PurgeOld(ctx)
	if exists(unmatched.ID) {
		t.Error("unmatched release decided more than UnmatchedRetention ago was not purged")
	}
	if !exists(matched.ID) {
		t.Error("matched release younger than Retention was purged")
	}
}

func TestPurgeOldKeepsUpgrades(t *testing.T) {
	h := setup(t, "push", config.Rules{}, nil)
	h.sonarr.profile.UpgradeAllowed = true
	ctx := context.Background()
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusPushed {
		t.Fatalf("expected pushed, got %s (%s)", got.Status, got.Reason)
	}
	*h.now = time.Now().Add(Retention * 3)
	h.e.PurgeOld(ctx)
	h.get(t, c.ID) // fails the test if it was deleted
}

func TestPurgeRemovedMedia(t *testing.T) {
	h := setup(t, "push", config.Rules{}, nil)
	h.sonarr.profile.UpgradeAllowed = true
	ctx := context.Background()
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusPushed {
		t.Fatalf("expected pushed, got %s (%s)", got.Status, got.Reason)
	}
	exists := func() bool {
		_, err := h.e.store.Get(ctx, c.ID)
		return err == nil
	}

	h.e.PurgeRemoved(ctx) // the episode is still in Sonarr
	if !exists() {
		t.Fatal("upgrade purged while its episode is still in the library")
	}

	// Sonarr is down: nothing may be removed even though the check is due.
	h.sonarr.down, h.sonarr.removed = true, true
	*h.now = h.now.Add(libraryCheckEvery)
	h.e.PurgeRemoved(ctx)
	if !exists() {
		t.Fatal("upgrade purged while Sonarr was unreachable")
	}

	// Back up, series deleted, but the last check was under a day ago.
	h.sonarr.down = false
	*h.now = h.now.Add(time.Hour)
	h.e.PurgeRemoved(ctx)
	if !exists() {
		t.Fatal("library check ran again before libraryCheckEvery elapsed")
	}

	*h.now = h.now.Add(libraryCheckEvery)
	h.e.PurgeRemoved(ctx)
	if exists() {
		t.Fatal("upgrade kept after its series was removed from Sonarr")
	}
	if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", 10, false); n != 0 {
		t.Fatalf("upgrade history left behind: %d", n)
	}
}

func TestDelayBypass(t *testing.T) {
	score := func(n int) *int { return &n }
	cases := []struct {
		name    string
		quality string
		score   *int
		title   string
		skip    bool
	}{
		{"quality met", "WEBDL-1080p", nil, "Show.S01E02.1080p.WEB-DL", true},
		{"quality not met", "WEBDL-1080p", nil, "Show.S01E02.720p.WEB-DL.GOOD", false},
		{"quality group name", "720p", nil, "Show.S01E02.720p.WEB-DL.GOOD", true},
		{"quality not in profile", "Remux-2160p", nil, "Show.S01E02.1080p.WEB-DL", false},
		{"score met", "", score(50), "Show.S01E02.720p.WEB-DL.GOOD", true},
		{"score not met", "", score(50), "Show.S01E02.1080p.WEB-DL", false},
		{"both met", "WEBDL-1080p", score(50), "Show.S01E02.1080p.WEB-DL.GOOD", true},
		{"both: only quality met", "WEBDL-1080p", score(50), "Show.S01E02.1080p.WEB-DL", false},
		{"both: only score met", "WEBDL-1080p", score(50), "Show.S01E02.720p.WEB-DL.GOOD", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			h := setup(t, "push", config.Rules{Delay: config.Duration(6 * time.Hour),
				DelayBypassQuality: tc.quality, DelayBypassFormatScore: tc.score}, nil)
			h.sonarr.profile.UpgradeAllowed = true

			c := h.submit(t, tc.title)
			if c.Status != store.StatusHeld {
				t.Fatalf("expected held, got %s (%s)", c.Status, c.Reason)
			}
			h.e.Tick(ctx)
			if pushed := len(h.sonarr.pushed) == 1; pushed != tc.skip {
				t.Fatalf("skip delay: want %v, pushed %v (%s)", tc.skip, h.sonarr.pushed, c.Reason)
			}
			if got := strings.Contains(c.Reason, "delay skipped"); got != tc.skip {
				t.Fatalf("reason %q: want delay skipped = %v", c.Reason, tc.skip)
			}
		})
	}
}

func TestDelayBypassReleasesHeldGroup(t *testing.T) {
	ctx := context.Background()
	minScore := 50
	h := setup(t, "push", config.Rules{Delay: config.Duration(6 * time.Hour), DelayBypassFormatScore: &minScore}, nil)
	h.sonarr.profile.UpgradeAllowed = true

	h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 0 {
		t.Fatalf("pushed before the delay: %v", h.sonarr.pushed)
	}
	// A release that skips the delay makes the whole hold due; the best one wins.
	h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD")
	h.e.Tick(ctx)
	if len(h.sonarr.pushed) != 1 || h.sonarr.pushed[0] != "Show.S01E02.1080p.WEB-DL.GOOD" {
		t.Fatalf("expected the GOOD release pushed, got %v", h.sonarr.pushed)
	}
}

func TestQualityProfilesFilter(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "push", config.Rules{QualityProfiles: []string{"Anime"}}, nil)
	h.sonarr.profile.UpgradeAllowed = true

	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if c.Status != store.StatusRejected || !strings.Contains(c.Reason, "quality_profiles") {
		t.Fatalf("profile %q is not listed, expected a rejection, got %s (%s)", h.sonarr.profile.Name, c.Status, c.Reason)
	}

	for _, sel := range []string{strings.ToUpper(h.sonarr.profile.Name), "1"} { // by name, any case, or by ID
		h.e.c().instances["sonarr"].Config.Rules.QualityProfiles = []string{"Anime", sel}
		if c := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD."+sel); c.Status == store.StatusRejected {
			t.Fatalf("profile selected by %q should be upgraded, got %s (%s)", sel, c.Status, c.Reason)
		}
		h.e.Tick(ctx)
	}
	if len(h.sonarr.pushed) != 2 {
		t.Fatalf("expected an upgrade pushed for each selection, got %v", h.sonarr.pushed)
	}
}

func TestQualityProfilesFilterBeforeImport(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloading {
		t.Fatalf("expected downloading, got %s (%s)", got.Status, got.Reason)
	}

	// The setting changes while the release downloads: it must not be imported.
	h.e.c().instances["sonarr"].Config.Rules.QualityProfiles = []string{"Anime"}
	h.client.finishAll()
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusRejected || !strings.Contains(got.Reason, "quality_profiles") {
		t.Fatalf("expected rejection before import, got %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.imports) != 0 {
		t.Fatal("imported for an unlisted profile")
	}
}

// ---- the *arr's own queue ----

// queueSetup has no episode file, with the *arr downloading a 720p release for it.
func queueSetup(t *testing.T, mode string, rules config.Rules) *harness {
	h := setup(t, mode, rules, nil)
	h.sonarr.profile.UpgradeAllowed = true
	h.sonarr.fileID, h.sonarr.fileQual = 0, ""
	h.sonarr.queue = []string{"Show.S01E02.720p.WEB-DL"}
	return h
}

// lands imports the queued download as the episode file.
func (h *harness) lands() {
	h.sonarr.mu.Lock()
	defer h.sonarr.mu.Unlock()
	h.sonarr.queue, h.sonarr.fileID, h.sonarr.fileQual = nil, 100, "WEBDL-720p"
}

func TestMissingWithoutQueueStillRejected(t *testing.T) {
	h := queueSetup(t, "push", config.Rules{})
	h.sonarr.queue = nil
	if c := h.submit(t, "Show.S01E02.1080p.WEB-DL"); c.Status != store.StatusRejected || c.Reason != "no existing file" {
		t.Fatalf("expected rejection for a missing item, got %s (%s)", c.Status, c.Reason)
	}
}

func TestQueuedDownloadJudgedAsFile(t *testing.T) {
	h := queueSetup(t, "push", config.Rules{})
	if c := h.submit(t, "Show.S01E02.720p.WEB-DL.x"); c.Status != store.StatusRejected || !strings.Contains(c.Reason, "queued") {
		t.Fatalf("a release no better than the queued one should be rejected, got %s (%s)", c.Status, c.Reason)
	}
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if c.Status != store.StatusHeld || !strings.Contains(c.Reason, "lands") || !strings.Contains(c.CurrentLabel, "queued WEBDL-720p") {
		t.Fatalf("an upgrade over the queued release should be held, got %s (%s; current %s)", c.Status, c.Reason, c.CurrentLabel)
	}
}

func TestQueueWaitPausesMaxHold(t *testing.T) {
	ctx := context.Background()
	h := queueSetup(t, "push", config.Rules{Delay: config.Duration(time.Hour), MaxHold: config.Duration(time.Hour)})
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")

	*h.now = h.now.Add(5 * time.Hour) // well past delay + max_hold
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	if got.Status != store.StatusHeld || !strings.Contains(got.Reason, "still downloading Show.S01E02.720p.WEB-DL") {
		t.Fatalf("should wait for the queued download, got %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.pushed) != 0 {
		t.Fatal("pushed while the *arr was still downloading")
	}

	h.lands()
	*h.now = h.now.Add(time.Minute)
	h.e.Tick(ctx) // the wait ends without expiring, and the 1080p beats the new 720p file
	if got := h.get(t, c.ID); got.Status != store.StatusPushed {
		t.Fatalf("expected pushed once the queued download landed, got %s (%s)", got.Status, got.Reason)
	}
	if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", 10, false); n != 1 {
		t.Fatalf("expected the push recorded as an upgrade, got %d", n)
	}
}

func TestQueueWaitMaxHoldResumes(t *testing.T) {
	ctx := context.Background()
	watching := true
	h := setup(t, "push", config.Rules{
		Delay: config.Duration(time.Hour), MaxHold: config.Duration(time.Hour),
		Playback: config.Playback{Enabled: true, Scope: "item"},
	}, tracearrServer(t, &watching))
	h.sonarr.profile.UpgradeAllowed = true
	h.sonarr.fileID, h.sonarr.fileQual = 0, ""
	h.sonarr.queue = []string{"Show.S01E02.720p.WEB-DL"}
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")

	*h.now = h.now.Add(2 * time.Hour) // the wait began at submit, before the delay ran out
	h.e.Tick(ctx)
	*h.now = h.now.Add(10 * time.Hour)
	h.lands()
	h.e.Tick(ctx) // wait ends; held back by playback with the full max_hold left
	if got := h.get(t, c.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "watched") {
		t.Fatalf("expected held for playback, got %s (%s)", got.Status, got.Reason)
	}
	*h.now = h.now.Add(61 * time.Minute)
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusExpired {
		t.Fatalf("max_hold should run again after the wait, got %s (%s)", got.Status, got.Reason)
	}
}

func TestQueuedDownloadFailsDropsRelease(t *testing.T) {
	ctx := context.Background()
	h := queueSetup(t, "push", config.Rules{})
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	h.sonarr.mu.Lock()
	h.sonarr.queue = nil // failed and removed; still no file
	h.sonarr.mu.Unlock()
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusRejected || !strings.Contains(got.Reason, "no existing file") {
		t.Fatalf("with missing: ignore the release should be dropped, got %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.pushed) != 0 {
		t.Fatal("nothing should be pushed")
	}
}

func TestQueueWaitImportMode(t *testing.T) {
	ctx := context.Background()
	h := queueSetup(t, "import", config.Rules{})
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusHeld || len(h.client.items) != 0 {
		t.Fatalf("should not download while the *arr is, got %s (%s)", got.Status, got.Reason)
	}
	h.lands()
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloading {
		t.Fatalf("expected downloading after the queued release landed, got %s (%s)", got.Status, got.Reason)
	}
}

func TestForceSkipsQueueWait(t *testing.T) {
	ctx := context.Background()
	h := queueSetup(t, "push", config.Rules{Delay: config.Duration(time.Hour)})
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	got, err := h.e.Force(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusPushed {
		t.Fatalf("a forced release should be pushed despite the queue, got %s (%s)", got.Status, got.Reason)
	}
}

func TestTorrentTimeoutAction(t *testing.T) {
	for _, tc := range []struct {
		action   string
		progress float64
		failed   bool
	}{
		{"", 0, true},
		{"", 0.5, false}, // the default is delete_if_empty
		{config.TimeoutDelete, 0.5, true},
		{config.TimeoutDeleteIfEmpty, 0, true},
		{config.TimeoutDeleteIfEmpty, 0.5, false},
		{config.TimeoutNone, 0, false},
	} {
		t.Run(tc.action+"/"+fmt.Sprint(tc.progress), func(t *testing.T) {
			ctx := context.Background()
			h := setup(t, "import", config.Rules{
				DownloadTimeout:      config.Duration(time.Hour),
				TorrentTimeoutAction: tc.action,
			}, nil)
			c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
			h.e.Tick(ctx)
			got := h.get(t, c.ID)
			if got.Status != store.StatusDownloading {
				t.Fatalf("expected downloading, got %s (%s)", got.Status, got.Reason)
			}
			h.client.mu.Lock()
			h.client.items[got.DownloadID].Progress = tc.progress
			h.client.mu.Unlock()
			*h.now = h.now.Add(2 * time.Hour)
			h.e.Tick(ctx)
			got = h.get(t, c.ID)
			if tc.failed {
				if got.Status != store.StatusFailed || len(h.client.removed) != 1 {
					t.Fatalf("expected failed and removed, got %s (%s), removed %v", got.Status, got.Reason, h.client.removed)
				}
				return
			}
			if got.Status != store.StatusDownloading || len(h.client.removed) != 0 {
				t.Fatalf("expected still downloading, got %s (%s), removed %v", got.Status, got.Reason, h.client.removed)
			}
			h.client.finishAll()
			h.e.Tick(ctx)
			if got := h.get(t, c.ID); got.Status != store.StatusImported {
				t.Fatalf("kept torrent should still import once finished, got %s (%s)", got.Status, got.Reason)
			}
		})
	}
}

func TestRepacksNotPreferred(t *testing.T) {
	h := setup(t, "push", config.Rules{Delay: config.Duration(time.Hour), RepacksSkipDelay: true}, nil)
	h.sonarr.profile.UpgradeAllowed = true
	h.sonarr.propers = arr.PropersDoNotPrefer

	// The fake reports a 720p file, so a 720p PROPER is only a newer revision of it.
	rp := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER")
	if rp.Status != store.StatusRejected || !strings.HasPrefix(rp.Reason, "repacks not preferred; ") {
		t.Fatalf("a repack the *arr doesn't prefer should be rejected, got %s (%s)", rp.Status, rp.Reason)
	}
	// A better score still makes it an upgrade, but not a repack: it waits out the delay.
	good := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER.GOOD")
	if good.Status != store.StatusHeld || good.SkipDelay || !strings.HasPrefix(good.Reason, "repacks not preferred; custom format score") {
		t.Fatalf("expected a held score upgrade, got %s skip=%v (%s)", good.Status, good.SkipDelay, good.Reason)
	}
}

// The *arr grabs propers/repacks itself even with upgrades off. A release for an
// episode that has a file is judged against the *arr's download too.
func TestArrUpgradeInQueue(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{RepacksSkipDelay: true}, nil)
	h.sonarr.queue = []string{"Show.S01E02.720p.WEB-DL.PROPER"}

	if c := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER"); c.Status != store.StatusRejected || !strings.HasPrefix(c.Reason, "queued ") {
		t.Fatalf("the *arr's own repack should beat the same release, got %s (%s)", c.Status, c.Reason)
	}
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if c.Status != store.StatusHeld || !strings.Contains(c.Reason, "lands") ||
		!strings.Contains(c.CurrentLabel, "WEBDL-720p (0), queued WEBDL-720p") {
		t.Fatalf("an upgrade over both should wait for the *arr's download, got %s (%s; current %s)", c.Status, c.Reason, c.CurrentLabel)
	}
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusHeld || len(h.client.items) != 0 {
		t.Fatalf("should not download while the *arr is, got %s (%s)", got.Status, got.Reason)
	}
	h.lands()
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloading {
		t.Fatalf("expected downloading once the *arr's download landed, got %s (%s)", got.Status, got.Reason)
	}
}

// "Do not upgrade automatically" stops the *arr taking pushed propers/repacks,
// but its import still takes them, so in import mode they still count.
func TestDoNotUpgradeRepacks(t *testing.T) {
	for _, mode := range []string{"push", "import"} {
		t.Run(mode, func(t *testing.T) {
			h := setup(t, mode, config.Rules{RepacksSkipDelay: true}, nil)
			h.sonarr.profile.UpgradeAllowed = mode == "push"
			h.sonarr.propers = arr.PropersDoNotUpgrade
			c := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER")
			if mode == "push" {
				if c.Status != store.StatusRejected || c.Reason != "repacks not preferred; proper/repack downloading is disabled" {
					t.Fatalf("push mode should leave the repack alone, got %s (%s)", c.Status, c.Reason)
				}
				return
			}
			if c.Status != store.StatusHeld || !c.SkipDelay || strings.Contains(c.Reason, "not preferred") {
				t.Fatalf("import mode should take the repack, got %s skip=%v (%s)", c.Status, c.SkipDelay, c.Reason)
			}
		})
	}
}

// A torrent the client already has outside improvearr's category is someone
// else's: the release is rejected, not tracked, and not counted as a download failure.
func TestAlreadyInClient(t *testing.T) {
	ctx := context.Background()
	h := setup(t, "import", config.Rules{}, nil)
	h.client.addErr = fmt.Errorf("%w: qbittorrent has this torrent in category %q", download.ErrAlreadyInClient, "sonarr")
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	if got.Status != store.StatusRejected || got.DownloadFailed || got.DownloadID != "" ||
		!strings.Contains(got.Reason, `category "sonarr" (probably sonarr's own download)`) {
		t.Fatalf("expected a rejection, got %s failed=%v id=%q (%s)", got.Status, got.DownloadFailed, got.DownloadID, got.Reason)
	}
}

// A REPACK is only an upgrade over a file from the same release group.
func TestRepackReleaseGroup(t *testing.T) {
	for _, mode := range []string{"push", "import"} {
		t.Run(mode, func(t *testing.T) {
			h := setup(t, mode, config.Rules{}, nil)
			h.sonarr.profile.UpgradeAllowed = true
			h.sonarr.fileGroup = "FLUX"
			if c := h.submit(t, "Show.S01E02.720p.WEB-DL.REPACK-NTb"); c.Status != store.StatusRejected ||
				c.Reason != "repack from a different release group (NTb; existing file is FLUX)" {
				t.Fatalf("expected a different-group rejection, got %s (%s)", c.Status, c.Reason)
			}
			if c := h.submit(t, "Show.S01E02.720p.WEB-DL.REPACK-FLUX"); c.Status != store.StatusHeld {
				t.Fatalf("a repack from the file's group should be held, got %s (%s)", c.Status, c.Reason)
			}
			if c := h.submit(t, "Show.S01E02.720p.WEB-DL.PROPER-NTb"); c.Status != store.StatusHeld {
				t.Fatalf("a proper needs no group match, got %s (%s)", c.Status, c.Reason)
			}
		})
	}
}
