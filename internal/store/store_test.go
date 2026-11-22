package store

import (
	"context"
	"database/sql"
	"path/filepath"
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
