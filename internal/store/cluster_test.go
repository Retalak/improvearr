package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// RelatedGroups lists the unfinished groups of an instance that share an
// item, oldest first, leaving out finished releases and other instances.
func TestRelatedGroups(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	add := func(inst, title, group string, items []int, status Status) {
		t.Helper()
		c := &Candidate{Instance: inst, GroupKey: group, Source: "t", Title: title, Protocol: "torrent",
			ItemIDs: items, Status: status, FirstSeen: t0, HoldUntil: t0}
		if err := st.Insert(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	add("s", "S01", "s:1", []int{1, 2, 3}, StatusHeld)
	add("s", "E09", "s:9", []int{9}, StatusDownloading)
	add("s", "E02 done", "s:2", []int{2}, StatusImported)
	add("r", "E02 elsewhere", "r:2", []int{2}, StatusHeld)
	add("s", "E05", "s:5", []int{5}, StatusHeld)
	related, err := st.RelatedGroups(ctx, "s", []int{2, 9})
	if err != nil || strings.Join(related, ",") != "s:1,s:9" {
		t.Errorf("related groups: %v %v", related, err)
	}
}
