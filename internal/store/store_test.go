package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigrateAddsManualColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// A database created before the manual column existed.
	if _, err := db.Exec(`CREATE TABLE candidates (id INTEGER PRIMARY KEY AUTOINCREMENT, instance TEXT NOT NULL,
		group_key TEXT NOT NULL, source TEXT NOT NULL, title TEXT NOT NULL, download_url TEXT NOT NULL DEFAULT '',
		magnet_url TEXT NOT NULL DEFAULT '', protocol TEXT NOT NULL, indexer TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0, publish_date INTEGER, media_title TEXT NOT NULL DEFAULT '',
		item_ids TEXT NOT NULL DEFAULT '[]', item_label TEXT NOT NULL DEFAULT '', quality TEXT NOT NULL DEFAULT '',
		quality_rank INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 0, format_score INTEGER NOT NULL DEFAULT 0,
		current_label TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
		first_seen INTEGER NOT NULL, hold_until INTEGER NOT NULL, decided_at INTEGER,
		download_client TEXT NOT NULL DEFAULT '', download_id TEXT NOT NULL DEFAULT '', download_path TEXT NOT NULL DEFAULT '',
		progress REAL NOT NULL DEFAULT 0, command_id INTEGER NOT NULL DEFAULT 0, import_plan TEXT NOT NULL DEFAULT '',
		stage_at INTEGER NOT NULL DEFAULT 0, UNIQUE(instance, title, indexer))`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	c := &Candidate{Instance: "s", GroupKey: "g", Source: "t", Title: "x", Protocol: "torrent",
		Status: StatusHeld, FirstSeen: time.Now(), HoldUntil: time.Now()}
	if err := st.Insert(ctx, c); err != nil {
		t.Fatal(err)
	}
	c.Manual = true
	if err := st.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Get(ctx, c.ID); err != nil || !got.Manual {
		t.Fatalf("manual flag not persisted after migration: %+v %v", got, err)
	}
}

func TestMigrateBackfillsUnmatched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// A database created before the unmatched column existed.
	if _, err := db.Exec(`CREATE TABLE candidates (id INTEGER PRIMARY KEY AUTOINCREMENT, instance TEXT NOT NULL,
		group_key TEXT NOT NULL, source TEXT NOT NULL, title TEXT NOT NULL, download_url TEXT NOT NULL DEFAULT '',
		magnet_url TEXT NOT NULL DEFAULT '', protocol TEXT NOT NULL, indexer TEXT NOT NULL DEFAULT '',
		size INTEGER NOT NULL DEFAULT 0, publish_date INTEGER, media_title TEXT NOT NULL DEFAULT '',
		item_ids TEXT NOT NULL DEFAULT '[]', item_label TEXT NOT NULL DEFAULT '', quality TEXT NOT NULL DEFAULT '',
		quality_rank INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 0, format_score INTEGER NOT NULL DEFAULT 0,
		current_label TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
		first_seen INTEGER NOT NULL, hold_until INTEGER NOT NULL, decided_at INTEGER,
		download_client TEXT NOT NULL DEFAULT '', download_id TEXT NOT NULL DEFAULT '', download_path TEXT NOT NULL DEFAULT '',
		progress REAL NOT NULL DEFAULT 0, command_id INTEGER NOT NULL DEFAULT 0, import_plan TEXT NOT NULL DEFAULT '',
		stage_at INTEGER NOT NULL DEFAULT 0, UNIQUE(instance, title, indexer));
		INSERT INTO candidates (instance, group_key, source, title, protocol, item_ids, status, first_seen, hold_until) VALUES
		('s', '', 't', 'unmatched', 'torrent', 'null', 'rejected', 1, 1),
		('s', 's:10', 't', 'matched', 'torrent', '[10]', 'rejected', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got := map[string]bool{}
	cs, err := st.List(context.Background(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		got[c.Title] = c.Unmatched
	}
	if !got["unmatched"] || got["matched"] {
		t.Fatalf("unmatched after migration = %v", got)
	}
}

func TestUpgradeCountExcludesRepacks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// An upgrades table created before the repack column existed, with one old upgrade.
	if _, err := db.Exec(`CREATE TABLE upgrades (id INTEGER PRIMARY KEY AUTOINCREMENT, instance TEXT NOT NULL,
		item_id INTEGER NOT NULL, candidate_id INTEGER NOT NULL, at INTEGER NOT NULL);
		INSERT INTO upgrades (instance, item_id, candidate_id, at) VALUES ('s', 1, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	c := &Candidate{Instance: "s", GroupKey: "g", Source: "t", Title: "x", Protocol: "torrent",
		Status: StatusImported, FirstSeen: time.Now(), HoldUntil: time.Now(), ItemIDs: []int{1, 2}}
	if err := s.Insert(ctx, c); err != nil {
		t.Fatal(err)
	}
	// A season pack that is a repack for item 1 but a real upgrade for item 2.
	if err := s.RecordUpgrade(ctx, "s", []int{1, 2}, []int{1}, c.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		item    int
		exclude bool
		want    int
	}{{1, false, 2}, {1, true, 1}, {2, false, 1}, {2, true, 1}} {
		if n, err := s.UpgradeCount(ctx, "s", tc.item, tc.exclude); err != nil || n != tc.want {
			t.Errorf("UpgradeCount(item %d, exclude %v) = %d, %v; want %d", tc.item, tc.exclude, n, err, tc.want)
		}
	}
}

func TestTimeStatePersists(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.GetTime(ctx, "k"); err != nil || ok {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	want := time.Date(2026, 11, 22, 10, 30, 0, 123, time.UTC)
	if err := s.SetTime(ctx, "k", want.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTime(ctx, "k", want); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, ok, err := s.GetTime(ctx, "k")
	if err != nil || !ok || !got.Equal(want) {
		t.Fatalf("after reopen: got %v ok=%v err=%v, want %v", got, ok, err, want)
	}
}

func TestPurgeDecided(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "purge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now()
	old, recent := now.Add(-31*24*time.Hour), now.Add(-29*24*time.Hour)
	add := func(title string, st Status, decided time.Time) int64 {
		t.Helper()
		c := &Candidate{Instance: "s", GroupKey: "g", Source: "t", Title: title, Protocol: "torrent",
			Status: st, FirstSeen: old, HoldUntil: old}
		if err := s.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
		if st.Terminal() {
			c.DecidedAt = &decided
		}
		c.StageAt = decided
		if err := s.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	oldRejected := add("old-rejected", StatusRejected, old)
	oldFailed := add("old-failed", StatusFailed, old)
	recentRejected := add("recent-rejected", StatusRejected, recent)
	oldHeld := add("old-held", StatusHeld, old)
	oldDownloading := add("old-downloading", StatusDownloading, old)
	oldUpgrade := add("old-imported", StatusImported, old)
	if err := s.RecordUpgrade(ctx, "s", []int{1}, nil, oldUpgrade); err != nil {
		t.Fatal(err)
	}
	oldPushed := add("old-pushed", StatusPushed, old) // no upgrades row: still kept
	week := now.Add(-8 * 24 * time.Hour)
	addUnmatched := func(title string, st Status) int64 {
		t.Helper()
		c := &Candidate{Instance: "s", Source: "t", Title: title, Protocol: "torrent", Status: st,
			FirstSeen: week, HoldUntil: week, StageAt: week, DecidedAt: &week, Unmatched: true}
		if err := s.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	oldUnmatched := addUnmatched("old-unmatched", StatusRejected)
	recentUnmatched := addUnmatched("recent-unmatched", StatusRejected)
	recentDecided := now.Add(-6 * 24 * time.Hour)
	if c, err := s.Get(ctx, recentUnmatched); err != nil {
		t.Fatal(err)
	} else {
		c.DecidedAt = &recentDecided
		if err := s.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	n, err := s.PurgeDecided(ctx, now.Add(-30*24*time.Hour), now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("purged %d rows, want 3", n)
	}
	for _, id := range []int64{oldRejected, oldFailed, oldUnmatched} {
		if _, err := s.Get(ctx, id); err != sql.ErrNoRows {
			t.Errorf("candidate %d should be purged, got err=%v", id, err)
		}
	}
	for _, id := range []int64{recentRejected, oldHeld, oldDownloading, oldUpgrade, oldPushed, recentUnmatched} {
		if _, err := s.Get(ctx, id); err != nil {
			t.Errorf("candidate %d should be kept: %v", id, err)
		}
	}
	if got, _ := s.UpgradeCount(ctx, "s", 1, false); got != 1 {
		t.Errorf("upgrade count = %d, want 1", got)
	}
}

func TestDeleteUpgraded(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "upgraded.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(instance, title string, st Status) int64 {
		t.Helper()
		c := &Candidate{Instance: instance, GroupKey: "g", Source: "t", Title: title, Protocol: "torrent",
			Status: st, FirstSeen: time.Now(), HoldUntil: time.Now(), ItemIDs: []int{1, 2}}
		if err := s.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	imported := add("s", "imported", StatusImported)
	pushed := add("s", "pushed", StatusPushed)
	rejected := add("s", "rejected", StatusRejected)
	add("other", "elsewhere", StatusImported)
	if err := s.RecordUpgrade(ctx, "s", []int{1, 2}, nil, imported); err != nil {
		t.Fatal(err)
	}

	up, err := s.Upgraded(ctx, "s")
	if err != nil || len(up) != 2 || up[0].ID != imported || up[1].ID != pushed {
		t.Fatalf("Upgraded = %+v, %v; want imported and pushed of instance s", up, err)
	}
	if len(up[0].ItemIDs) != 2 {
		t.Fatalf("item IDs not loaded: %v", up[0].ItemIDs)
	}

	if err := s.DeleteUpgraded(ctx, imported); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, imported); err != sql.ErrNoRows {
		t.Fatalf("imported candidate not deleted: %v", err)
	}
	if n, _ := s.UpgradeCount(ctx, "s", 1, false); n != 0 {
		t.Fatalf("upgrade rows left behind: %d", n)
	}
	// Only imported/pushed candidates can be deleted this way.
	if err := s.DeleteUpgraded(ctx, rejected); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, rejected); err != nil {
		t.Fatalf("rejected candidate deleted by DeleteUpgraded: %v", err)
	}
}

func TestPage(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "page.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now()
	add := func(title, group string, st Status) {
		t.Helper()
		c := &Candidate{Instance: "s", GroupKey: group, Source: "t", Title: title, Protocol: "torrent",
			Status: st, FirstSeen: now, HoldUntil: now}
		if err := s.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	// Inserted oldest first: a1, b1, lone1, a2, lone2, rej, b2.
	add("a1", "a", StatusHeld)
	add("b1", "b", StatusHeld)
	add("lone1", "", StatusHeld)
	add("a2", "a", StatusHeld)
	add("lone2", "", StatusHeld)
	add("rej", "a", StatusRejected)
	add("b2", "b", StatusHeld)

	titles := func(cs []Candidate) (out []string) {
		for _, c := range cs {
			out = append(out, c.Title)
		}
		return out
	}
	check := func(name string, opts PageOpts, wantTotal int, want ...string) {
		t.Helper()
		cs, total, err := s.Page(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := titles(cs); total != wantTotal || strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: got %v (total %d), want %v (total %d)", name, got, total, want, wantTotal)
		}
	}
	held := []Status{StatusHeld}
	check("releases p1", PageOpts{Statuses: held, Limit: 2}, 6, "b2", "lone2")
	check("releases p2", PageOpts{Statuses: held, Limit: 2, Offset: 2}, 6, "a2", "lone1")
	check("all statuses", PageOpts{Limit: 1}, 7, "b2")
	// Entries: b (newest b2), lone2, a (newest a2), lone1. Groups stay whole.
	check("entries p1", PageOpts{Statuses: held, Limit: 2, Grouped: true}, 4, "b2", "b1", "lone2")
	check("entries p2", PageOpts{Statuses: held, Limit: 2, Offset: 2, Grouped: true}, 4, "a2", "a1", "lone1")
	check("entries past end", PageOpts{Statuses: held, Limit: 2, Offset: 4, Grouped: true}, 4)

	if n, err := s.CountEntries(ctx, StatusHeld); err != nil || n != 4 {
		t.Errorf("CountEntries(held) = %d, %v; want 4", n, err)
	}
}

func TestPageFilter(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "filter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now()
	add := func(c Candidate) {
		t.Helper()
		c.Source, c.FirstSeen, c.HoldUntil = "prowlarr", now, now
		if c.Status == "" {
			c.Status = StatusRejected
		}
		if err := s.Insert(ctx, &c); err != nil {
			t.Fatal(err)
		}
	}
	add(Candidate{Instance: "sonarr", Title: "Show.S01E01.1080p", MediaTitle: "Show", Protocol: "torrent", Indexer: "Alpha", Reason: "not an upgrade"})
	add(Candidate{Instance: "sonarr", Title: "Nothing.S01E01", Protocol: "usenet", Indexer: "Beta",
		Reason: "release does not match anything in sonarr", Unmatched: true})
	add(Candidate{Instance: "radarr", Title: "Film.2020.2160p", MediaTitle: "Film", Protocol: "torrent", Indexer: "Beta",
		Status: StatusHeld})
	add(Candidate{Instance: "radarr", Title: "Odd_100%.Name", Protocol: "torrent",
		Reason: "release does not match anything in radarr", Unmatched: true})

	check := func(name string, opts PageOpts, want ...string) {
		t.Helper()
		cs, total, err := s.Page(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range cs {
			got = append(got, c.Title)
		}
		if total != len(want) || strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: got %v (total %d), want %v", name, got, total, want)
		}
	}
	all := "Odd_100%.Name,Film.2020.2160p,Nothing.S01E01,Show.S01E01.1080p"
	check("no filter", PageOpts{}, strings.Split(all, ",")...)
	check("exclude unmatched", PageOpts{Filter: Filter{Unmatched: UnmatchedExclude}}, "Film.2020.2160p", "Show.S01E01.1080p")
	check("only unmatched", PageOpts{Filter: Filter{Unmatched: UnmatchedOnly}}, "Odd_100%.Name", "Nothing.S01E01")
	check("instance", PageOpts{Filter: Filter{Instances: []string{"radarr"}}}, "Odd_100%.Name", "Film.2020.2160p")
	check("protocol", PageOpts{Filter: Filter{Protocols: []string{"usenet"}}}, "Nothing.S01E01")
	check("search title, any case", PageOpts{Filter: Filter{Search: "show 1080P"}}, "Show.S01E01.1080p")
	check("search indexer", PageOpts{Filter: Filter{Search: "beta"}}, "Film.2020.2160p", "Nothing.S01E01")
	check("search reason", PageOpts{Filter: Filter{Search: "upgrade"}}, "Show.S01E01.1080p")
	check("wildcards are literal", PageOpts{Filter: Filter{Search: "_100%"}}, "Odd_100%.Name")
	check("percent alone", PageOpts{Filter: Filter{Search: "%"}}, "Odd_100%.Name")
	check("combined", PageOpts{Statuses: []Status{StatusRejected}, Filter: Filter{Instances: []string{"sonarr"}, Unmatched: UnmatchedExclude}},
		"Show.S01E01.1080p")
}

func TestPageGroupedFilterKeepsWholeGroups(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "grouped.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now()
	add := func(title, group, protocol string, st Status) {
		t.Helper()
		c := &Candidate{Instance: "s", GroupKey: group, Source: "t", Title: title, Protocol: protocol,
			Status: st, FirstSeen: now, HoldUntil: now}
		if err := s.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	add("a.torrent", "a", "torrent", StatusHeld)
	add("a.usenet", "a", "usenet", StatusHeld)
	add("a.rejected", "a", "usenet", StatusRejected)
	add("b.torrent", "b", "torrent", StatusHeld)
	add("lone.usenet", "", "usenet", StatusHeld)

	cs, total, err := s.Page(ctx, PageOpts{Statuses: []Status{StatusHeld}, Grouped: true,
		Filter: Filter{Protocols: []string{"usenet"}}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		mark := ""
		if c.FilteredOut {
			mark = "-"
		}
		got = append(got, mark+c.Title)
	}
	// Group a matches through a.usenet and comes back whole (held releases only), b not at all.
	want := "lone.usenet,a.usenet,-a.torrent"
	if total != 2 || strings.Join(got, ",") != want {
		t.Errorf("got %v (total %d), want %s (total 2)", got, total, want)
	}

	// Without a filter nothing is marked.
	cs, _, err = s.Page(ctx, PageOpts{Statuses: []Status{StatusHeld}, Grouped: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.FilteredOut {
			t.Errorf("%s marked filtered out without a filter", c.Title)
		}
	}
}

// The database is readable only by improvearr's user, new or made by an
// earlier version as 0644.
func TestDatabaseFileMode(t *testing.T) {
	dir := t.TempDir()
	fresh, old := filepath.Join(dir, "new.db"), filepath.Join(dir, "old.db")
	if err := os.WriteFile(old, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{fresh, old} {
		st, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetString(context.Background(), "k", "v"); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{p, p + "-wal"} {
			if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %v, err %v; want 0600", filepath.Base(f), fi.Mode().Perm(), err)
			}
		}
		st.Close()
	}
}
