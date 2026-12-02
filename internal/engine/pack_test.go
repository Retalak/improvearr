package engine

import (
	"context"
	"encoding/json"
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
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/store"
)

// fakePackSonarr serves one series ("Show", id 1) whose season 2 has four
// episodes, S02E01–S02E04 with IDs 21–24. "Show.S02.<quality>" parses as a
// season pack of all four, "Show.S02E01E02.<quality>" as one file for the
// first two, and "Show.S02E03.<quality>" as that one episode. Each episode has its own file quality ("" = no file).
type fakePackSonarr struct {
	mu      sync.Mutex
	quality map[int]string // episode ID -> its file's quality name
	fileIDs map[int]int    // episode ID -> its file ID
	queue   map[int]string // episode ID -> title of the *arr's own queued download
	pushed  []string
	imports [][]arr.ImportFile
	profile *arr.QualityProfile
	// importNoop makes imports complete without replacing any file.
	importNoop bool
}

var packEpisodes = []int{21, 22, 23, 24}

func newFakePackSonarr(quals ...string) *fakePackSonarr {
	f := &fakePackSonarr{quality: map[int]string{}, fileIDs: map[int]int{}, queue: map[int]string{}, profile: testProfile()}
	for i, id := range packEpisodes {
		f.quality[id] = quals[i]
		if quals[i] != "" {
			f.fileIDs[id] = 200 + id
		}
	}
	return f
}

// setQuality replaces an episode's file, as an import outside the test would.
func (f *fakePackSonarr) setQuality(ep int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.quality[ep] = name
	f.fileIDs[ep] += 1000
}

func (f *fakePackSonarr) episodesFor(title string) ([]int, bool) {
	if strings.Contains(title, "S02E01E02") {
		return packEpisodes[:2], false
	}
	if i := strings.Index(title, "S02E0"); i >= 0 {
		n, _ := strconv.Atoi(title[i+5 : i+6])
		return []int{20 + n}, false
	}
	return packEpisodes, true
}

func (f *fakePackSonarr) episodeJSON(id int) map[string]any {
	return map[string]any{"id": id, "seasonNumber": 2, "episodeNumber": id - 20,
		"hasFile": f.fileIDs[id] != 0, "episodeFileId": f.fileIDs[id]}
}

func (f *fakePackSonarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	switch {
	case r.URL.Path == "/api/v3/parse":
		title := r.URL.Query().Get("title")
		qid, qname := qualityFor(title)
		ids, pack := f.episodesFor(title)
		eps := []any{}
		for _, id := range ids {
			eps = append(eps, f.episodeJSON(id))
		}
		_ = enc.Encode(map[string]any{
			"title":             title,
			"parsedEpisodeInfo": map[string]any{"quality": qualityJSON(qid, qname, revisionFor(title)), "fullSeason": pack},
			"series":            map[string]any{"id": 1, "title": "Show", "tvdbId": 42, "qualityProfileId": 1},
			"episodes":          eps,
			"customFormatScore": scoreFor(title),
		})
	case strings.HasPrefix(r.URL.Path, "/api/v3/episodefile/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/v3/episodefile/"))
		for ep, fid := range f.fileIDs {
			if fid == id {
				qid, _ := qualityFor(f.quality[ep])
				_ = enc.Encode(map[string]any{"id": id, "quality": qualityJSON(qid, f.quality[ep], 1), "customFormatScore": 0})
				return
			}
		}
		http.NotFound(w, r)
	case r.URL.Path == "/api/v3/episode":
		eps := []any{}
		for _, s := range r.URL.Query()["episodeIds"] {
			id, _ := strconv.Atoi(s)
			eps = append(eps, f.episodeJSON(id))
		}
		_ = enc.Encode(eps)
	case r.URL.Path == "/api/v3/queue/details":
		recs := []any{}
		for _, s := range r.URL.Query()["episodeIds"] {
			id, _ := strconv.Atoi(s)
			if title, ok := f.queue[id]; ok {
				qid, qname := qualityFor(title)
				recs = append(recs, map[string]any{
					"episodeId": id, "title": title, "quality": qualityJSON(qid, qname, 1),
					"customFormatScore": scoreFor(title), "trackedDownloadState": "downloading",
				})
			}
		}
		_ = enc.Encode(recs)
	case r.URL.Path == "/api/v3/config/mediamanagement":
		_ = enc.Encode(map[string]any{"downloadPropersAndRepacks": ""})
	case r.URL.Path == "/api/v3/qualityprofile/1":
		_ = enc.Encode(f.profile)
	case r.URL.Path == "/api/v3/release/push":
		var body arr.PushRelease
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		f.pushed = append(f.pushed, body.Title)
		_, _ = w.Write([]byte(`[{"approved":true,"rejections":[]}]`))
	case r.URL.Path == "/api/v3/manualimport":
		// One file per episode the release covers, all of the release's quality.
		folder := r.URL.Query().Get("folder")
		name := filepath.Base(folder)
		qid, qname := qualityFor(name)
		ids, _ := f.episodesFor(name)
		items := []any{}
		for _, id := range ids {
			items = append(items, map[string]any{
				"path": folder + "/e" + strconv.Itoa(id) + ".mkv", "name": "e" + strconv.Itoa(id) + ".mkv",
				"series": map[string]any{"id": 1}, "episodes": []any{map[string]any{"id": id}},
				"quality": qualityJSON(qid, qname, revisionFor(name)), "customFormatScore": scoreFor(name),
				"languages": []any{map[string]any{"id": 1, "name": "English"}}, "rejections": []any{},
			})
		}
		_ = enc.Encode(items)
	case r.URL.Path == "/api/v3/command" && r.Method == http.MethodPost:
		var body struct {
			Files []arr.ImportFile `json:"files"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.imports = append(f.imports, body.Files)
		for _, file := range body.Files {
			if f.importNoop {
				break
			}
			_, qname := qualityFor(file.FolderName)
			for _, ep := range file.EpisodeIDs {
				f.quality[ep] = qname
				f.fileIDs[ep] += 1000
			}
		}
		_ = enc.Encode(map[string]any{"id": 7, "status": "queued"})
	case r.URL.Path == "/api/v3/command/7":
		_ = enc.Encode(map[string]any{"id": 7, "status": "completed"})
	default:
		http.NotFound(w, r)
	}
}

type packHarness struct {
	e      *Engine
	sonarr *fakePackSonarr
	client *fakeClient
	now    *time.Time
}

// setupPack starts an engine against a fakePackSonarr whose four episodes
// have files of these qualities ("" = no file).
func setupPack(t *testing.T, mode string, rules config.Rules, quals ...string) *packHarness {
	t.Helper()
	fs := newFakePackSonarr(quals...)
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	rules.Missing, rules.Playback.Scope, rules.Schedule.Gate = "ignore", "item", "import"
	if rules.PackMinUpgradePercent == 0 {
		rules.PackMinUpgradePercent = 50
	}
	inst := &Instance{
		Config: config.ArrInstance{Name: "sonarr", Mode: mode, ImportMode: "auto", Rules: rules},
		Client: arr.New("sonarr", arr.Sonarr, srv.URL, "k"),
	}
	fc := &fakeClient{items: map[string]*download.Item{}}
	e := New(st, []*Instance{inst}, []download.Client{fc}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	return &packHarness{e: e, sonarr: fs, client: fc, now: &now}
}

func (h *packHarness) submit(t *testing.T, title string) *store.Candidate {
	t.Helper()
	c, err := h.e.Submit(context.Background(), "sonarr", Release{Title: title, DownloadURL: "http://x/" + title, Indexer: "idx"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (h *packHarness) get(t *testing.T, id int64) *store.Candidate {
	t.Helper()
	c, err := h.e.store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const pack1080 = "Show.S02.1080p.WEB-DL"

// A pack that upgrades half the season is queued, downloaded and imported for
// those episodes only; the others keep their files and their upgrade counts.
func TestPackPartialUpgradeImported(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{}, "WEBDL-720p", "WEBDL-720p", "WEBDL-1080p", "WEBDL-1080p")

	c := h.submit(t, pack1080)
	if c.Status != store.StatusHeld {
		t.Fatalf("pack upgrading 2 of 4 episodes should be held at 50%%, got %s (%s)", c.Status, c.Reason)
	}
	if !strings.Contains(c.Reason, "not an upgrade for 2 of 4 episodes (S02E03: ") || !strings.Contains(c.Reason, "+1 more") {
		t.Fatalf("reason should say which episodes it doesn't upgrade: %s", c.Reason)
	}

	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusDownloading {
		t.Fatalf("expected downloading, got %s (%s)", got.Status, got.Reason)
	}
	h.client.finishAll()
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	if got.Status != store.StatusImported {
		t.Fatalf("expected imported, got %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.imports) != 1 || len(h.sonarr.imports[0]) != 2 {
		t.Fatalf("only the two upgraded episodes should be imported: %+v", h.sonarr.imports)
	}
	for _, f := range h.sonarr.imports[0] {
		if !slices.Contains([]int{21, 22}, f.EpisodeIDs[0]) {
			t.Fatalf("imported a file for episode %d, which was already 1080p", f.EpisodeIDs[0])
		}
	}
	for ep, want := range map[int]int{21: 1, 22: 1, 23: 0, 24: 0} {
		if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", ep, false); n != want {
			t.Errorf("episode %d: %d upgrades recorded, want %d", ep, n, want)
		}
	}
}

func TestPackBelowMinUpgradePercent(t *testing.T) {
	h := setupPack(t, "import", config.Rules{PackMinUpgradePercent: 75}, "WEBDL-720p", "WEBDL-720p", "WEBDL-1080p", "WEBDL-1080p")
	c := h.submit(t, pack1080)
	if c.Status != store.StatusRejected ||
		!strings.Contains(c.Reason, "upgrade for only 2 of 4 episodes (pack_min_upgrade_percent: 75%); S02E03: ") {
		t.Fatalf("2 of 4 is below 75%%: got %s (%s)", c.Status, c.Reason)
	}
}

// The threshold rounds up: 50% of 3 episodes needs 2.
func TestPackMinUpgradePercentRoundsUp(t *testing.T) {
	h := setupPack(t, "import", config.Rules{}, "WEBDL-720p", "WEBDL-1080p", "WEBDL-1080p", "")
	if c := h.submit(t, pack1080); c.Status != store.StatusRejected || !strings.Contains(c.Reason, "only 1 of 3") {
		t.Fatalf("1 of 3 is below 50%%: got %s (%s)", c.Status, c.Reason)
	}
}

// Episodes without a file don't count either way.
func TestPackMissingEpisodesNotCounted(t *testing.T) {
	h := setupPack(t, "import", config.Rules{}, "WEBDL-720p", "WEBDL-1080p", "", "")
	c := h.submit(t, pack1080)
	if c.Status != store.StatusHeld || !strings.Contains(c.Reason, "2 of 4 episodes missing") ||
		!strings.Contains(c.Reason, "not an upgrade for 1 of 2 episodes") {
		t.Fatalf("1 of 2 episodes with a file is 50%%: got %s (%s)", c.Status, c.Reason)
	}
}

// An episode at max_upgrades counts as not upgraded.
func TestPackEpisodeAtUpgradeLimit(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{MaxUpgrades: 1}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	earlier := &store.Candidate{Instance: "sonarr", GroupKey: "sonarr:21", Source: "test", Title: "Show.S02E01.720p",
		Protocol: "torrent", Status: store.StatusImported, FirstSeen: *h.now, HoldUntil: *h.now}
	if err := h.e.store.Insert(ctx, earlier); err != nil {
		t.Fatal(err)
	}
	if err := h.e.store.RecordUpgrade(ctx, "sonarr", []int{21}, nil, earlier.ID); err != nil {
		t.Fatal(err)
	}
	c := h.submit(t, pack1080)
	if c.Status != store.StatusHeld || !strings.Contains(c.Reason, "not an upgrade for 1 of 4 episodes (S02E01: upgrade limit reached (1/1))") {
		t.Fatalf("got %s (%s)", c.Status, c.Reason)
	}
}

// capEpisode records an earlier upgrade of episode id, putting it at max_upgrades: 1.
func capEpisode(t *testing.T, h *packHarness, id int) {
	t.Helper()
	ctx := context.Background()
	earlier := &store.Candidate{Instance: "sonarr", GroupKey: fmt.Sprintf("sonarr:%d", id), Source: "test",
		Title: "Show.S02E01.720p", Protocol: "torrent", Status: store.StatusImported, FirstSeen: *h.now, HoldUntil: *h.now}
	if err := h.e.store.Insert(ctx, earlier); err != nil {
		t.Fatal(err)
	}
	if err := h.e.store.RecordUpgrade(ctx, "sonarr", []int{id}, nil, earlier.ID); err != nil {
		t.Fatal(err)
	}
}

// With packs_bypass_max_upgrades, a pack grabbed for the other episodes also
// replaces the file of an episode at max_upgrades; without it, that file is skipped.
func TestPacksBypassMaxUpgrades(t *testing.T) {
	for _, bypass := range []bool{false, true} {
		t.Run(fmt.Sprint(bypass), func(t *testing.T) {
			ctx := context.Background()
			h := setupPack(t, "import", config.Rules{MaxUpgrades: 1, PacksBypassMaxUpgrades: bypass},
				"WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
			capEpisode(t, h, 21)
			c := h.submit(t, pack1080)
			if c.Status != store.StatusHeld || !strings.Contains(c.Reason, "S02E01: upgrade limit reached (1/1)") {
				t.Fatalf("the capped episode still doesn't count toward the pack: got %s (%s)", c.Status, c.Reason)
			}
			h.e.Tick(ctx)
			h.client.finishAll()
			h.e.Tick(ctx)
			got := h.get(t, c.ID)
			if got.Status != store.StatusImported {
				t.Fatalf("expected imported, got %s (%s)", got.Status, got.Reason)
			}
			var imported []int
			for _, f := range h.sonarr.imports[0] {
				imported = append(imported, f.EpisodeIDs...)
			}
			if slices.Contains(imported, 21) != bypass {
				t.Fatalf("episode 21 imported = %v, want %v (imported %v)", !bypass, bypass, imported)
			}
			want := map[int]int{21: 1, 22: 1, 23: 1, 24: 1}
			if bypass {
				want[21] = 2
			}
			for ep, n := range want {
				if got, _ := h.e.store.UpgradeCount(ctx, "sonarr", ep, false); got != n {
					t.Errorf("episode %d: %d upgrades recorded, want %d", ep, got, n)
				}
			}
		})
	}
}

// Capped episodes don't help a pack qualify, bypass or not.
func TestPacksBypassMaxUpgradesStillNeedsShare(t *testing.T) {
	h := setupPack(t, "import", config.Rules{MaxUpgrades: 1, PacksBypassMaxUpgrades: true},
		"WEBDL-720p", "WEBDL-720p", "WEBDL-1080p", "WEBDL-1080p")
	capEpisode(t, h, 21)
	if c := h.submit(t, pack1080); c.Status != store.StatusRejected || !strings.Contains(c.Reason, "only 1 of 4") {
		t.Fatalf("1 of 4 is below 50%%: got %s (%s)", c.Status, c.Reason)
	}
}

// The share is checked again before the grab, against the library as it is then.
func TestPackRecheckedBeforeGrab(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{Delay: config.Duration(time.Hour)},
		"WEBDL-720p", "WEBDL-720p", "WEBDL-1080p", "WEBDL-1080p")
	c := h.submit(t, pack1080)
	if c.Status != store.StatusHeld {
		t.Fatalf("expected held, got %s (%s)", c.Status, c.Reason)
	}
	h.sonarr.setQuality(21, "WEBDL-1080p") // E01 upgraded by another release meanwhile
	*h.now = h.now.Add(2 * time.Hour)
	h.e.Tick(ctx)
	got := h.get(t, c.ID)
	if got.Status != store.StatusRejected || !strings.Contains(got.Reason, "no longer an upgrade: upgrade for only 1 of 4 episodes") {
		t.Fatalf("1 of 4 left is below 50%%: got %s (%s)", got.Status, got.Reason)
	}
	if len(h.client.items) != 0 {
		t.Fatal("should not have downloaded")
	}
}

// In push mode the *arr judges a pack as a whole, so every episode must be an upgrade.
func TestPackPushNeedsEveryEpisode(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "push", config.Rules{}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-1080p")
	if c := h.submit(t, pack1080); c.Status != store.StatusRejected || !strings.HasPrefix(c.Reason, "S02E04: ") {
		t.Fatalf("push mode needs every episode upgraded: got %s (%s)", c.Status, c.Reason)
	}

	// With one episode missing and the rest upgraded, the pack is pushed and
	// only the upgraded episodes count toward max_upgrades.
	h = setupPack(t, "push", config.Rules{}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "")
	c := h.submit(t, pack1080)
	h.e.Tick(ctx)
	if got := h.get(t, c.ID); got.Status != store.StatusPushed {
		t.Fatalf("expected pushed, got %s (%s)", got.Status, got.Reason)
	}
	for ep, want := range map[int]int{21: 1, 22: 1, 23: 1, 24: 0} {
		if n, _ := h.e.store.UpgradeCount(ctx, "sonarr", ep, false); n != want {
			t.Errorf("episode %d: %d upgrades recorded, want %d", ep, n, want)
		}
	}
}

// A multi-episode release that isn't a pack is one file: all or nothing.
func TestMultiEpisodeFileNeedsEveryEpisode(t *testing.T) {
	h := setupPack(t, "import", config.Rules{PackMinUpgradePercent: 1}, "WEBDL-720p", "WEBDL-1080p", "", "")
	if c := h.submit(t, "Show.S02E01E02.1080p.WEB-DL"); c.Status != store.StatusRejected || !strings.HasPrefix(c.Reason, "S02E02: ") {
		t.Fatalf("got %s (%s)", c.Status, c.Reason)
	}
}

// A pack is judged against the *arr's queued first download like an existing file.
func TestPackAgainstQueuedDownload(t *testing.T) {
	h := setupPack(t, "import", config.Rules{}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "")
	h.sonarr.queue[24] = "Show.S02E04.1080p.WEB-DL"
	c := h.submit(t, pack1080)
	if c.Status != store.StatusHeld || !strings.Contains(c.Reason, "S02E04: queued ") ||
		!strings.Contains(c.Reason, "grabbed once sonarr's download of Show.S02E04.1080p.WEB-DL lands") {
		t.Fatalf("got %s (%s)", c.Status, c.Reason)
	}
}
