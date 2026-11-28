package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Holds saved before clusters existed are merged when the store opens: groups
// sharing an item become one, named after the oldest, with its deadline.
func TestOpenMergesOverlappingHolds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	add := func(title, group string, items []int, status Status, hold time.Time) *Candidate {
		t.Helper()
		c := &Candidate{Instance: "s", GroupKey: group, Source: "t", Title: title, Protocol: "torrent",
			ItemIDs: items, Status: status, FirstSeen: t0, HoldUntil: hold}
		if err := st.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	e1 := add("E01", "s:1", []int{1}, StatusHeld, t0.Add(time.Hour))
	pack := add("S01", "s:1,2,3", []int{1, 2, 3}, StatusHeld, t0.Add(2*time.Hour))
	e3 := add("E03", "s:3", []int{3}, StatusDownloading, t0)
	lone := add("E09", "s:9", []int{9}, StatusHeld, t0.Add(3*time.Hour))
	other := add("E01 elsewhere", "r:1", []int{1}, StatusHeld, t0.Add(3*time.Hour)) // another instance
	other.Instance = "r"
	if _, err := st.db.Exec(`UPDATE candidates SET instance='r' WHERE id=?`, other.ID); err != nil {
		t.Fatal(err)
	}
	old := add("E02 done", "s:2", []int{2}, StatusImported, t0)
	st.Close()

	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	want := map[int64]string{e1.ID: "s:1", pack.ID: "s:1", e3.ID: "s:1", lone.ID: "s:9", other.ID: "r:1", old.ID: "s:2"}
	for id, key := range want {
		c, err := st.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if c.GroupKey != key {
			t.Errorf("%s: group %q, want %q", c.Title, c.GroupKey, key)
		}
	}
	if c, _ := st.Get(ctx, pack.ID); !c.HoldUntil.Equal(t0.Add(time.Hour)) {
		t.Errorf("merged pack should take the cluster's earliest deadline, due %s", c.HoldUntil)
	}
	if related, err := st.RelatedGroups(ctx, "s", []int{2, 9}); err != nil || len(related) != 2 || related[0] != "s:1" {
		t.Errorf("related groups: %v %v", related, err)
	}
}
