package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
)

var hourDelay = config.Rules{Delay: config.Duration(time.Hour)}

func (h *packHarness) downloads() []string {
	h.client.mu.Lock()
	defer h.client.mu.Unlock()
	var out []string
	for id := range h.client.items {
		out = append(out, strings.TrimPrefix(id, "hash-"))
	}
	slices.Sort(out)
	return out
}

// A pack arriving after a single episode joins its hold: it gets what is left
// of the episode's delay, and on a tie the pack wins and covers the episode.
func TestClusterPackJoinsEpisodeHold(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	ep := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	start := *h.now
	*h.now = h.now.Add(30 * time.Minute)
	pack := h.submit(t, pack1080)
	if pack.GroupKey != ep.GroupKey || !pack.HoldUntil.Equal(start.Add(time.Hour)) {
		t.Fatalf("pack should join the episode's hold: keys %q / %q, due %s", ep.GroupKey, pack.GroupKey, pack.HoldUntil)
	}

	*h.now = start.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.downloads(); !slices.Equal(got, []string{pack1080}) {
		t.Fatalf("only the pack should download, got %v", got)
	}
	if got := h.get(t, ep.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "better release was chosen ("+pack1080+")") {
		t.Fatalf("the episode should wait on the pack: got %s (%s)", got.Status, got.Reason)
	}

	// Once the pack is imported the episode is no longer an upgrade: superseded by it.
	h.client.finishAll()
	h.e.Tick(ctx)
	h.e.Tick(ctx)
	if got := h.get(t, ep.ID); got.Status != store.StatusSuperseded ||
		!strings.HasPrefix(got.Reason, "a better release was imported: "+pack1080+"; ") {
		t.Fatalf("the pack superseded the episode: got %s (%s)", got.Status, got.Reason)
	}
}

// A better single episode wins its episode; the pack downloads alongside it
// and imports only the episodes it won.
func TestClusterBetterEpisodeAndPackSplitEpisodes(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	pack := h.submit(t, pack1080)
	ep := h.submit(t, "Show.S02E03.1080p.WEB-DL.GOOD")
	if ep.GroupKey != pack.GroupKey || !ep.HoldUntil.Equal(pack.HoldUntil) {
		t.Fatalf("episode should join the pack's hold")
	}

	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.downloads(); !slices.Equal(got, []string{pack1080, ep.Title}) {
		t.Fatalf("both should download, got %v", got)
	}
	if got := h.get(t, pack.ID); !slices.Equal(got.OwnedIDs, []int{21, 22, 24}) || got.OwnedLabel != "S02E01–E02, S02E04" {
		t.Fatalf("pack should own every episode but E03, got %v %q", got.OwnedIDs, got.OwnedLabel)
	}
	if got := h.get(t, ep.ID); !slices.Equal(got.OwnedIDs, []int{23}) {
		t.Fatalf("episode should own E03, got %v", got.OwnedIDs)
	}

	h.client.finishAll()
	h.e.Tick(ctx)
	for _, c := range []*store.Candidate{pack, ep} {
		if got := h.get(t, c.ID); got.Status != store.StatusImported {
			t.Fatalf("%s: %s (%s)", c.Title, got.Status, got.Reason)
		}
	}
	imported := map[int]int{}
	for _, files := range h.sonarr.imports {
		for _, f := range files {
			for _, id := range f.EpisodeIDs {
				imported[id]++
			}
		}
	}
	if len(imported) != 4 || imported[21] != 1 || imported[22] != 1 || imported[23] != 1 || imported[24] != 1 {
		t.Fatalf("every episode should be imported exactly once, got %v", imported)
	}
}

// Releases in one cluster that own different episodes are grabbed together.
func TestClusterDisjointReleasesGrabbedTogether(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL.GOOD")
	e4 := h.submit(t, "Show.S02E04.1080p.WEB-DL.GOOD")
	if e1.GroupKey == e4.GroupKey {
		t.Fatal("unrelated episodes should not share a hold")
	}
	pack := h.submit(t, pack1080) // links them
	if got := h.get(t, e4.ID); got.GroupKey != e1.GroupKey || pack.GroupKey != e1.GroupKey {
		t.Fatalf("pack should merge the holds: %q %q %q", e1.GroupKey, got.GroupKey, pack.GroupKey)
	}

	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.downloads(); !slices.Equal(got, []string{pack1080, e1.Title, e4.Title}) {
		t.Fatalf("all three should download, got %v", got)
	}
	if got := h.get(t, pack.ID); !slices.Equal(got.OwnedIDs, []int{22, 23}) {
		t.Fatalf("pack should own E02 and E03 (2 of 4 is 50%%), got %v", got.OwnedIDs)
	}
}

// Merging holds keeps the earliest deadline: the delay runs from the
// cluster's first release.
func TestClusterMergeKeepsEarliestDeadline(t *testing.T) {
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	start := *h.now
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	*h.now = h.now.Add(20 * time.Minute)
	e4 := h.submit(t, "Show.S02E04.1080p.WEB-DL")
	*h.now = h.now.Add(20 * time.Minute)
	pack := h.submit(t, pack1080)
	for _, c := range []*store.Candidate{e1, e4, pack} {
		if got := h.get(t, c.ID); !got.HoldUntil.Equal(start.Add(time.Hour)) {
			t.Errorf("%s: due %s, want %s", c.Title, got.HoldUntil, start.Add(time.Hour))
		}
	}
}

// A cluster can outlive the release it is named after; a later release for
// those items that shares nothing with what is left gets a hold of its own.
func TestClusterKeyNotReused(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	pack := h.submit(t, pack1080)
	e4 := h.submit(t, "Show.S02E04.1080p.WEB-DL")
	for _, c := range []*store.Candidate{e1, pack} {
		if err := h.e.Reject(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	*h.now = h.now.Add(30 * time.Minute)
	again := h.submit(t, "Show.S02E01.1080p.WEB-DL.GOOD")
	if again.GroupKey == e4.GroupKey || again.GroupKey != e1.GroupKey+"#2" {
		t.Fatalf("new E01 release should get its own hold, got %q (E04 is in %q)", again.GroupKey, e4.GroupKey)
	}
	if !again.HoldUntil.Equal(h.now.Add(time.Hour)) {
		t.Fatalf("new hold should start its own delay, due %s", again.HoldUntil)
	}
}

// A release can't be forced while another release for some of its items is in flight.
func TestClusterForceBlockedByOverlap(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	ep := h.submit(t, "Show.S02E02.1080p.WEB-DL.GOOD")
	h.e.Tick(ctx)
	if got := h.get(t, ep.ID); got.Status != store.StatusDownloading {
		t.Fatalf("episode: %s (%s)", got.Status, got.Reason)
	}
	pack := h.submit(t, pack1080)
	if _, err := h.e.Force(ctx, pack.ID); err == nil || !strings.Contains(err.Error(), "in flight") {
		t.Fatalf("forcing the pack should fail while E02 downloads, got %v", err)
	}
	other := h.submit(t, "Show.S02E04.1080p.WEB-DL")
	if other.GroupKey != ep.GroupKey {
		t.Fatalf("E04 joins through the pack: %q vs %q", other.GroupKey, ep.GroupKey)
	}
	if _, err := h.e.Force(ctx, other.ID); err != nil {
		t.Fatalf("E04 shares nothing with what's in flight: %v", err)
	}
}

// In dry run the marks follow the same rules.
func TestClusterDryRun(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	h.e.c().instances["sonarr"].Config.DryRun = true
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL.GOOD")
	pack := h.submit(t, pack1080)
	e1worse := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	e4 := h.submit(t, "Show.S02E04.1080p.WEB-DL.GOOD")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	want := map[int64]string{
		e1.ID:      "dry run: would download via qbit",
		e4.ID:      "dry run: would download via qbit",
		pack.ID:    "dry run: would download via qbit for S02E02–E03 (2 of its 4 episodes)",
		e1worse.ID: "dry run: a better release would be chosen (" + e1.Title + "); this one would wait in case it fails",
	}
	for id, w := range want {
		if got := h.get(t, id); got.Reason != w {
			t.Errorf("%s: %q, want %q", got.Title, got.Reason, w)
		}
	}
	if len(h.downloads()) != 0 {
		t.Fatal("dry run downloaded")
	}
}

// A pack that keeps too few episodes after better releases took theirs is
// beaten, and the episodes it would have imported go to the next best.
func TestClusterPackBelowThresholdAfterSplit(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{Delay: config.Duration(time.Hour), PackMinUpgradePercent: 75},
		"WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	pack := h.submit(t, pack1080)
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL.GOOD")
	e2 := h.submit(t, "Show.S02E02.1080p.WEB-DL.GOOD")
	e3 := h.submit(t, "Show.S02E03.1080p.WEB-DL") // worse than the pack: same quality, pack wins the tie
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, e1.Title) {
		t.Fatalf("pack keeps 2 of 4 < 75%% and should wait: %s (%s)", got.Status, got.Reason)
	}
	if got := h.downloads(); !slices.Equal(got, []string{e1.Title, e2.Title, e3.Title}) {
		t.Fatalf("the three episodes should download, got %v", got)
	}
}

// A file for several episodes is imported whole, so it can't lose one of them.
func TestClusterMultiEpisodeFileIsWhole(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	double := h.submit(t, "Show.S02E01E02.1080p.WEB-DL")
	e2 := h.submit(t, "Show.S02E02.1080p.WEB-DL.GOOD")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.get(t, double.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, e2.Title) {
		t.Fatalf("double episode lost E02 and should wait: %s (%s)", got.Status, got.Reason)
	}
	if got := h.downloads(); !slices.Equal(got, []string{e2.Title}) {
		t.Fatalf("got %v", got)
	}
}

// Episodes in flight belong to the release importing them. A pack still
// keeping enough episodes is grabbed without them; one that doesn't waits,
// since it may be the best for them once they land.
func TestClusterInFlightEpisodes(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	h.e.Tick(ctx)
	if got := h.get(t, e1.ID); got.Status != store.StatusDownloading {
		t.Fatalf("E01: %s (%s)", got.Status, got.Reason)
	}
	pack := h.submit(t, pack1080)
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusDownloading || !slices.Equal(got.OwnedIDs, []int{22, 23, 24}) {
		t.Fatalf("pack should download without E01: %s %v (%s)", got.Status, got.OwnedIDs, got.Reason)
	}

	h = setupPack(t, "import", config.Rules{PackMinUpgradePercent: 100}, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	e1 = h.submit(t, "Show.S02E01.1080p.WEB-DL")
	h.e.Tick(ctx)
	pack = h.submit(t, pack1080)
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld || got.Reason != "waiting: "+e1.Title+" is in flight with some of its episodes" {
		t.Fatalf("pack needs every episode and should wait: %s (%s)", got.Status, got.Reason)
	}
}

// choose on its own: ties, owned lists and files filling gaps.
func TestChoose(t *testing.T) {
	cand := func(id int64, items ...int) store.Candidate { return store.Candidate{ID: id, ItemIDs: items} }
	held := []store.Candidate{cand(1, 21), cand(2, 21, 22, 23, 24), cand(3, 24)}
	evs := map[int64]*evaluation{
		1: {upgrades: []int{21}, need: 1},
		2: {upgrades: []int{21, 22, 23}, noFile: []int{24}, pack: true, need: 2},
		3: {noFile: []int{24}, need: 0}, // not really possible (no file = not an upgrade), but must not own anything
	}
	got := choose(held, evs, map[int]bool{})
	if got[1].outcome != picked || !slices.Equal(got[1].owned, []int{21}) {
		t.Errorf("1: %+v", got[1])
	}
	if got[2].outcome != picked || !slices.Equal(got[2].owned, []int{22, 23, 24}) {
		t.Errorf("2: %+v (should fill E04, which has no file)", got[2])
	}
	if got[3].outcome != beaten {
		t.Errorf("3: %+v", got[3])
	}
}

// Releases saved before owned episodes existed import every episode, as before.
func TestOwnedDefaultsToAllItems(t *testing.T) {
	c := store.Candidate{ItemIDs: []int{1, 2}}
	if !slices.Equal(c.Owned(), []int{1, 2}) {
		t.Fatal(c.Owned())
	}
	c.OwnedIDs = []int{2}
	if !slices.Equal(c.Owned(), []int{2}) {
		t.Fatal(c.Owned())
	}
}

func (f *fakePackSonarr) setQueue(ep int, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if title == "" {
		delete(f.queue, ep)
	} else {
		f.queue[ep] = title
	}
}

// In push mode a release is pushed whole: on a tie the pack goes and covers
// the episode, which is superseded naming it.
func TestPushClusterPackWinsTie(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "push", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	ep := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	pack := h.submit(t, pack1080)
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if !slices.Equal(h.sonarr.pushed, []string{pack1080}) {
		t.Fatalf("only the pack should be pushed, got %v", h.sonarr.pushed)
	}
	if got := h.get(t, ep.ID); got.Status != store.StatusSuperseded || got.Reason != "a better release was chosen: "+pack.Title {
		t.Fatalf("episode: %s (%s)", got.Status, got.Reason)
	}
}

// A better single episode is pushed first; the pack waits until Sonarr's
// download of it is gone from the queue, then is re-checked. A pushed pack
// must upgrade every episode, so it is dropped once E03 is better.
func TestPushClusterBetterEpisodeFirst(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "push", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	pack := h.submit(t, pack1080)
	ep := h.submit(t, "Show.S02E03.1080p.WEB-DL.GOOD")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if !slices.Equal(h.sonarr.pushed, []string{ep.Title}) {
		t.Fatalf("the better episode should be pushed first, got %v", h.sonarr.pushed)
	}
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "still downloading "+ep.Title) {
		t.Fatalf("pack should wait for the push: %s (%s)", got.Status, got.Reason)
	}

	// Sonarr hasn't shown the grab in its queue yet: keep waiting.
	*h.now = h.now.Add(time.Minute)
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "picking up "+ep.Title) {
		t.Fatalf("pack should wait for Sonarr to pick the push up: %s (%s)", got.Status, got.Reason)
	}
	h.sonarr.setQueue(23, ep.Title)
	*h.now = h.now.Add(5 * time.Minute)
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, "still downloading "+ep.Title) {
		t.Fatalf("pack should wait while Sonarr downloads: %s (%s)", got.Status, got.Reason)
	}

	// Sonarr imported E03.
	h.sonarr.setQueue(23, "")
	h.sonarr.setQuality(23, "WEBDL-1080p")
	*h.now = h.now.Add(10 * time.Minute)
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusRejected || !strings.Contains(got.Reason, "no longer an upgrade: S02E03") {
		t.Fatalf("pack should be dropped: %s (%s)", got.Status, got.Reason)
	}
	if len(h.sonarr.pushed) != 1 {
		t.Fatalf("pushed %v", h.sonarr.pushed)
	}
}

// Releases that are each the best for their episodes and share none are pushed together.
func TestPushClusterDisjointBest(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "push", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	e1 := h.submit(t, "Show.S02E01.1080p.WEB-DL.GOOD")
	h.submit(t, pack1080)
	e4 := h.submit(t, "Show.S02E04.1080p.WEB-DL.GOOD")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	got := slices.Clone(h.sonarr.pushed)
	slices.Sort(got)
	if !slices.Equal(got, []string{e1.Title, e4.Title}) {
		t.Fatalf("both episodes should be pushed, got %v", got)
	}
}

func TestPushOrder(t *testing.T) {
	c := func(id int64, rank, score int, items ...int) store.Candidate {
		return store.Candidate{ID: id, QualityRank: rank, FormatScore: score, ItemIDs: items}
	}
	// Held order: best first, wider first on a tie.
	held := []store.Candidate{c(1, 3, 50, 23), c(2, 3, 0, 21, 22, 23, 24), c(3, 3, 0, 21), c(4, 1, 0, 24)}
	var ids []int64
	for _, o := range pushOrder(held) {
		ids = append(ids, o.ID)
	}
	if !slices.Equal(ids, []int64{1, 3, 2, 4}) {
		t.Fatalf("order %v: E03 and E01 are best for theirs; the pack and E04 aren't", ids)
	}
}

func TestEpisodesLabel(t *testing.T) {
	var items []arr.MediaItem
	for _, e := range []struct{ id, s, e int }{{1, 1, 9}, {2, 2, 1}, {3, 2, 2}, {4, 2, 3}, {5, 2, 5}, {6, 2, 6}, {7, 3, 1}} {
		items = append(items, arr.MediaItem{ID: e.id, Season: e.s, Episode: e.e})
	}
	if got := episodesLabel(items, []int{7, 2, 3, 4, 6, 1}); got != "S01E09, S02E01–E03, S02E06, S03E01" {
		t.Fatal(got)
	}
}

// A beaten release waits for the release that beat it, and is chosen if that
// one fails to start.
func TestClusterBeatenChosenWhenWinnerFailsToStart(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	// The best release is usenet, and no usenet client is configured.
	best, err := h.e.Submit(ctx, "sonarr", Release{Title: "Show.S02E01.1080p.WEB-DL.GOOD", DownloadURL: "http://x/nzb",
		Protocol: "usenet", Indexer: "idx"})
	if err != nil {
		t.Fatal(err)
	}
	next := h.submit(t, "Show.S02E01.1080p.WEB-DL")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.get(t, best.ID); got.Status != store.StatusFailed {
		t.Fatalf("best: %s (%s)", got.Status, got.Reason)
	}
	if got := h.get(t, next.ID); got.Status != store.StatusHeld {
		t.Fatalf("next should still be held: %s (%s)", got.Status, got.Reason)
	}
	h.e.Tick(ctx)
	if got := h.get(t, next.ID); got.Status != store.StatusDownloading {
		t.Fatalf("next should be chosen once the best failed: %s (%s)", got.Status, got.Reason)
	}
}

// ...and if that one fails later, while downloading.
func TestClusterBeatenChosenWhenWinnerFailsDownloading(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	pack := h.submit(t, pack1080)
	e2 := h.submit(t, "Show.S02E02.1080p.WEB-DL")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.downloads(); !slices.Equal(got, []string{pack1080}) {
		t.Fatalf("the pack wins the tie: %v", got)
	}
	for i := 0; i < 3; i++ { // waiting doesn't re-check it against Sonarr, and doesn't drop it
		h.e.Tick(ctx)
	}
	if got := h.get(t, e2.ID); got.Status != store.StatusHeld || got.Reason != "waiting: "+pack1080+" is in flight with some of its episodes" {
		t.Fatalf("E02 should wait on the pack: %s (%s)", got.Status, got.Reason)
	}

	if err := h.client.Remove(ctx, "hash-"+pack1080, true); err != nil { // the torrent vanishes from the client
		t.Fatal(err)
	}
	h.e.Tick(ctx) // the pack fails; E02 is chosen in the same tick
	if got := h.get(t, pack.ID); got.Status != store.StatusFailed {
		t.Fatalf("pack: %s (%s)", got.Status, got.Reason)
	}
	if got := h.get(t, e2.ID); got.Status != store.StatusDownloading {
		t.Fatalf("E02 should download now: %s (%s)", got.Status, got.Reason)
	}
}

// A fallback takes over only fallback_delay after the release it waited on failed.
func TestClusterFallbackDelay(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{Delay: config.Duration(time.Hour), FallbackDelay: config.Duration(15 * time.Minute)},
		"WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	pack := h.submit(t, pack1080)
	e2 := h.submit(t, "Show.S02E02.1080p.WEB-DL")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	*h.now = h.now.Add(30 * time.Minute)
	if err := h.client.Remove(ctx, "hash-"+pack1080, true); err != nil {
		t.Fatal(err)
	}
	h.e.Tick(ctx) // the pack fails now
	if got := h.get(t, pack.ID); got.Status != store.StatusFailed {
		t.Fatalf("pack: %s (%s)", got.Status, got.Reason)
	}
	for _, after := range []time.Duration{0, 14 * time.Minute} {
		*h.now = h.now.Add(after)
		h.e.Tick(ctx)
		if got := h.get(t, e2.ID); got.Status != store.StatusHeld || !strings.Contains(got.Reason, pack1080+" failed; this release can take over at ") {
			t.Fatalf("E02 should wait out the fallback delay: %s (%s)", got.Status, got.Reason)
		}
	}
	*h.now = h.now.Add(time.Minute)
	h.e.Tick(ctx)
	if got := h.get(t, e2.ID); got.Status != store.StatusDownloading {
		t.Fatalf("E02 should take over 15m after the failure: %s (%s)", got.Status, got.Reason)
	}
}

// Waiting on another release doesn't count toward max_hold.
func TestClusterWaitPausesMaxHold(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", config.Rules{Delay: config.Duration(time.Hour), MaxHold: config.Duration(time.Hour)},
		"WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	h.submit(t, pack1080)
	e2 := h.submit(t, "Show.S02E02.1080p.WEB-DL")
	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx) // the pack downloads; E02 waits from now
	for i := 0; i < 6; i++ {
		*h.now = h.now.Add(30 * time.Minute)
		h.e.Tick(ctx)
	}
	if got := h.get(t, e2.ID); got.Status != store.StatusHeld {
		t.Fatalf("E02 waited 3h on the pack and must not expire: %s (%s)", got.Status, got.Reason)
	}
	if err := h.client.Remove(ctx, "hash-"+pack1080, true); err != nil {
		t.Fatal(err)
	}
	h.e.Tick(ctx)
	got := h.get(t, e2.ID)
	if got.Status != store.StatusDownloading {
		t.Fatalf("E02 should take over: %s (%s)", got.Status, got.Reason)
	}
	if !got.InflightWait.IsZero() || !got.HoldUntil.Equal(*h.now) {
		t.Fatalf("the wait should end and move the deadline on by it: wait %s, due %s, now %s", got.InflightWait, got.HoldUntil, *h.now)
	}
}

// fallback_delay only follows download client failures: a failed import or a
// manual reject hands the episodes over at once.
func TestClusterFallbackDelayOnlyForDownloadFailures(t *testing.T) {
	ctx := context.Background()
	rules := config.Rules{Delay: config.Duration(time.Hour), FallbackDelay: config.Duration(15 * time.Minute)}
	start := func() (*packHarness, *store.Candidate, *store.Candidate) {
		h := setupPack(t, "import", rules, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
		pack := h.submit(t, pack1080)
		e2 := h.submit(t, "Show.S02E02.1080p.WEB-DL")
		*h.now = h.now.Add(time.Hour)
		h.e.Tick(ctx)
		if got := h.get(t, pack.ID); got.Status != store.StatusDownloading {
			t.Fatalf("pack: %s (%s)", got.Status, got.Reason)
		}
		return h, pack, e2
	}

	t.Run("import failed", func(t *testing.T) {
		h, pack, e2 := start()
		h.sonarr.importNoop = true
		h.client.finishAll()
		h.e.Tick(ctx) // imported nothing: failed, and E02 takes over in the same tick
		if got := h.get(t, pack.ID); got.Status != store.StatusFailed || got.DownloadFailed {
			t.Fatalf("pack: %s download_failed=%v (%s)", got.Status, got.DownloadFailed, got.Reason)
		}
		if got := h.get(t, e2.ID); got.Status != store.StatusDownloading {
			t.Fatalf("E02 should take over at once: %s (%s)", got.Status, got.Reason)
		}
	})

	t.Run("rejected manually", func(t *testing.T) {
		h, pack, e2 := start()
		if err := h.e.Reject(ctx, pack.ID); err != nil {
			t.Fatal(err)
		}
		h.e.Tick(ctx)
		if got := h.get(t, e2.ID); got.Status != store.StatusDownloading {
			t.Fatalf("E02 should take over at once: %s (%s)", got.Status, got.Reason)
		}
	})

	t.Run("download failed", func(t *testing.T) {
		h, pack, e2 := start()
		if err := h.client.Remove(ctx, "hash-"+pack1080, true); err != nil {
			t.Fatal(err)
		}
		h.e.Tick(ctx)
		if got := h.get(t, pack.ID); got.Status != store.StatusFailed || !got.DownloadFailed {
			t.Fatalf("pack: %s download_failed=%v (%s)", got.Status, got.DownloadFailed, got.Reason)
		}
		if got := h.get(t, e2.ID); got.Status != store.StatusHeld {
			t.Fatalf("E02 should wait out the fallback delay: %s (%s)", got.Status, got.Reason)
		}
	})
}
