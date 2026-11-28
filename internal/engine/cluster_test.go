package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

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
	if got := h.get(t, ep.ID); got.Status != store.StatusSuperseded {
		t.Fatalf("the pack covers the episode: got %s (%s)", got.Status, got.Reason)
	}
}

// A better single episode is grabbed first; the pack waits for it, then is
// re-checked and imports the episodes it still upgrades.
func TestClusterBetterEpisodeFirstThenPack(t *testing.T) {
	ctx := context.Background()
	h := setupPack(t, "import", hourDelay, "WEBDL-720p", "WEBDL-720p", "WEBDL-720p", "WEBDL-720p")
	pack := h.submit(t, pack1080)
	ep := h.submit(t, "Show.S02E03.1080p.WEB-DL.GOOD")
	if ep.GroupKey != pack.GroupKey || !ep.HoldUntil.Equal(pack.HoldUntil) {
		t.Fatalf("episode should join the pack's hold")
	}

	*h.now = h.now.Add(time.Hour)
	h.e.Tick(ctx)
	if got := h.downloads(); !slices.Equal(got, []string{ep.Title}) {
		t.Fatalf("the better episode should download first, got %v", got)
	}
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld || got.Reason != waitingInFlight {
		t.Fatalf("pack should wait for the episode: %s (%s)", got.Status, got.Reason)
	}

	h.client.finishAll()
	h.e.Tick(ctx) // the episode is imported
	if got := h.get(t, ep.ID); got.Status != store.StatusImported {
		t.Fatalf("episode: %s (%s)", got.Status, got.Reason)
	}
	h.e.Tick(ctx) // the pack is re-checked: no longer an upgrade for E03, still for the rest
	if got := h.get(t, pack.ID); got.Status != store.StatusDownloading {
		t.Fatalf("pack should download now: %s (%s)", got.Status, got.Reason)
	}
	h.client.finishAll()
	h.e.Tick(ctx)
	if got := h.get(t, pack.ID); got.Status != store.StatusImported {
		t.Fatalf("pack: %s (%s)", got.Status, got.Reason)
	}
	var eps []int
	for _, f := range h.sonarr.imports[1] {
		eps = append(eps, f.EpisodeIDs...)
	}
	slices.Sort(eps)
	if !slices.Equal(eps, []int{21, 22, 24}) {
		t.Fatalf("pack should import every episode but E03, got %v", eps)
	}
}

// Releases in one cluster that share no item are grabbed together.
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
	if got := h.downloads(); !slices.Equal(got, []string{e1.Title, e4.Title}) {
		t.Fatalf("both episodes should download, got %v", got)
	}
	if got := h.get(t, pack.ID); got.Status != store.StatusHeld {
		t.Fatalf("pack should wait: %s (%s)", got.Status, got.Reason)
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
		pack.ID:    "dry run: would wait for another release for this item",
		e1worse.ID: "dry run: a better release would be chosen",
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
