package activity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteParseAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "improvearr.log")
	l, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	l.Printf(Queued, "sonarr: Show S01E01 — Show.S01E01.1080p (from %s)", "prowlarr")
	l.Printf(RSS, "polled Prowlarr: 100 releases, 3 new, 1 queued")
	l.Close()

	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], " [QUEUED] sonarr: Show S01E01") {
		t.Fatalf("unexpected file contents:\n%s", b)
	}
	e := ParseLine(lines[1])
	if e.Category != RSS || e.Message != "polled Prowlarr: 100 releases, 3 new, 1 queued" || e.Time == "" {
		t.Fatalf("parse: %+v", e)
	}

	// Reopening loads the tail of the file back into memory.
	l2, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if got := l2.Recent(10); len(got) != 2 || got[0].Category != Queued {
		t.Fatalf("backlog: %+v", got)
	}
}

func TestErrorsAreNotThrottled(t *testing.T) {
	l, err := Open(Options{Path: filepath.Join(t.TempDir(), "a.log")})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for range 5 {
		l.Errorf("qbittorrent: %s", "connection refused")
	}
	got := l.Recent(0)
	if len(got) != 5 {
		t.Fatalf("want every repeated error logged, got %d entries", len(got))
	}
	for _, e := range got {
		if e.Category != Error || e.Message != "qbittorrent: connection refused" {
			t.Fatalf("got %+v", e)
		}
	}
}

func TestDailyRotationAndRetention(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "improvearr.log")
	day := time.Date(2026, 1, 1, 23, 59, 0, 0, time.Local)
	l, err := Open(Options{Path: path, RetainDays: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.now = func() time.Time { return day }
	l.day = day.Format("2006-01-02")
	for i := range 4 {
		l.Printf(Info, "day %d", i)
		day = day.Add(24 * time.Hour)
	}
	rotated := l.rotatedFiles()
	if len(rotated) != 2 || !strings.HasSuffix(rotated[1], "improvearr.2026-01-03.log") {
		t.Fatalf("rotated files: %v", rotated)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "day 3") || strings.Contains(string(b), "day 2") {
		t.Fatalf("current file: %s", b)
	}
}

func TestSubscribe(t *testing.T) {
	l, err := Open(Options{Path: filepath.Join(t.TempDir(), "a.log")})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Printf(Info, "before")
	backlog, ch, stop := l.Subscribe(10)
	defer stop()
	if len(backlog) != 1 {
		t.Fatalf("backlog: %+v", backlog)
	}
	l.Printf(Upgraded, "after")
	select {
	case e := <-ch:
		if e.Message != "after" || e.Category != Upgraded {
			t.Fatalf("got %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("no entry delivered")
	}
}

func TestNilLogIsSafe(t *testing.T) {
	var l *Log
	l.Printf(Info, "x")
	l.Errorf("x")
	_ = l.Close()
	if len(l.Recent(5)) != 0 {
		t.Fatal("nil log has entries")
	}
}

func TestReconfigure(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(Options{Path: filepath.Join(dir, "a.log")})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Printf(Info, "before")
	newPath := filepath.Join(dir, "sub", "b.log")
	if err := l.Reconfigure(newPath, 2); err != nil {
		t.Fatal(err)
	}
	l.Printf(Info, "after")
	old, _ := os.ReadFile(filepath.Join(dir, "a.log"))
	cur, _ := os.ReadFile(newPath)
	if !strings.Contains(string(old), "before") || strings.Contains(string(old), "after") || !strings.Contains(string(cur), "after") {
		t.Fatalf("old=%q new=%q", old, cur)
	}
	if got := l.Recent(10); len(got) != 2 {
		t.Fatalf("backlog should be kept across the switch: %v", got)
	}
	if err := l.Reconfigure(filepath.Join(dir, "a.log", "nested.log"), 2); err == nil {
		t.Fatal("unopenable path should fail")
	}
	if l.Path() != newPath {
		t.Fatal("failed reconfigure should keep the current file")
	}
}

// The log is readable only by improvearr's user, including a file an
// earlier version created as 0644.
func TestLogFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "improvearr.log")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Open(Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("log mode %v, want 0600", fi.Mode().Perm())
	}
}
