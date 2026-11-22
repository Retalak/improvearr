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

func TestErrorThrottle(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l, err := Open(Options{Path: filepath.Join(t.TempDir(), "a.log"), ErrorEvery: 10 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.now = func() time.Time { return now }
	for range 5 {
		l.Errorf("qbit", "qbittorrent: connection refused")
	}
	if n := len(l.Recent(0)); n != 1 {
		t.Fatalf("want 1 entry while throttled, got %d", n)
	}
	now = now.Add(11 * time.Minute)
	l.Errorf("qbit", "qbittorrent: connection refused")
	got := l.Recent(0)
	if len(got) != 2 || !strings.Contains(got[1].Message, "repeated 4 more times") {
		t.Fatalf("after window: %+v", got)
	}
	l.Errorf("", "unkeyed")
	l.Errorf("", "unkeyed")
	if n := len(l.Recent(0)); n != 4 {
		t.Fatalf("unkeyed errors are never throttled, got %d entries", n)
	}
	l.Resolved("qbit")
	l.Errorf("qbit", "back again")
	if n := len(l.Recent(0)); n != 5 {
		t.Fatalf("resolved key logs at once, got %d entries", n)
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
	l.Errorf("k", "x")
	l.Resolved("k")
	_ = l.Close()
	if len(l.Recent(5)) != 0 {
		t.Fatal("nil log has entries")
	}
}
