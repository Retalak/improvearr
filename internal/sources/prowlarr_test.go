package sources

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
)

type memState map[string]time.Time

func (m memState) GetTime(_ context.Context, k string) (time.Time, bool, error) {
	t, ok := m[k]
	return t, ok, nil
}

func (m memState) SetTime(_ context.Context, k string, t time.Time) error {
	m[k] = t
	return nil
}

// memState only keeps times; saved sync results are dropped.
func (m memState) GetString(context.Context, string) (string, bool, error) { return "", false, nil }
func (m memState) SetString(context.Context, string, string) error         { return nil }

func TestFirstWait(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	interval := 15 * time.Minute
	cases := []struct {
		name string
		last *time.Time
		want time.Duration
	}{
		{"never polled", nil, 0},
		{"polled 5m ago", ptr(now.Add(-5 * time.Minute)), 10 * time.Minute},
		{"polled exactly one interval ago", ptr(now.Add(-interval)), 0},
		{"polled an hour ago", ptr(now.Add(-time.Hour)), 0},
		{"last poll in the future", ptr(now.Add(time.Hour)), interval},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := memState{}
			if c.last != nil {
				st[lastPollKey] = *c.last
			}
			p := NewProwlarr(config.Prowlarr{Interval: config.Duration(interval)}, nil, st, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
			p.now = func() time.Time { return now }
			if got := p.firstWait(context.Background(), interval); got != c.want {
				t.Fatalf("firstWait = %v, want %v", got, c.want)
			}
		})
	}
	p := NewProwlarr(config.Prowlarr{}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if got := p.firstWait(context.Background(), interval); got != 0 {
		t.Fatalf("nil state: firstWait = %v, want 0", got)
	}
}

func ptr[T any](v T) *T { return &v }

// A restart within the interval must not poll; one after it must, and the poll
// time must survive the restart via the store.
func TestRunRemembersLastPollAcrossRestarts(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Prowlarr{URL: srv.URL, Interval: config.Duration(time.Hour)}

	run := func(d time.Duration) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		NewProwlarr(cfg, nil, st, log, nil).Run(ctx)
	}

	run(200 * time.Millisecond) // first start: polls immediately
	if n := hits.Load(); n != 1 {
		t.Fatalf("first start: %d polls, want 1", n)
	}
	run(200 * time.Millisecond) // restart within the interval: no poll
	if n := hits.Load(); n != 1 {
		t.Fatalf("restart within interval: %d polls, want 1", n)
	}

	// Pretend the last poll was over an interval ago.
	if err := st.SetTime(context.Background(), lastPollKey, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	run(200 * time.Millisecond)
	if n := hits.Load(); n != 2 {
		t.Fatalf("restart after interval: %d polls, want 2", n)
	}
}

// The sync status records the last poll's counts and the next due time, and a
// restart restores the last poll from the store.
func TestSyncStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// One release outside the TV/movie categories: counted, but not new.
		_, _ = w.Write([]byte(`[{"guid":"a","title":"Some.Book","categories":[{"id":7000}]}]`))
	}))
	defer srv.Close()
	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Prowlarr{URL: srv.URL, Interval: config.Duration(time.Hour)}

	p := NewProwlarr(cfg, nil, st, log, nil)
	if s := p.Sync(); !s.Last.IsZero() || s.Result != nil {
		t.Fatalf("before running: %+v", s)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	p.Run(ctx)
	cancel()
	s := p.Sync()
	if s.Last.IsZero() || s.Running {
		t.Fatalf("after a poll: %+v", s)
	}
	if want := (SyncResult{Releases: 1}); s.Result == nil || *s.Result != want {
		t.Fatalf("result = %+v, want %+v", s.Result, want)
	}
	if got := s.Next.Sub(s.Last); got != time.Hour {
		t.Fatalf("next - last = %v, want 1h", got)
	}

	// A restart within the interval does not poll, but knows the last one.
	p2 := NewProwlarr(cfg, nil, st, log, nil)
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	p2.Run(ctx)
	cancel()
	s2 := p2.Sync()
	if !s2.Last.Equal(s.Last) || s2.Result == nil || *s2.Result != *s.Result || s2.Next.Sub(s.Next).Abs() > time.Second {
		t.Fatalf("after restart: %+v, want %+v", s2, s)
	}
}

func TestPing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/system/status" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("X-Api-Key") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := NewProwlarr(config.Prowlarr{URL: srv.URL, APIKey: "good"}, nil, nil, log, nil).Ping(context.Background()); err != nil {
		t.Fatalf("good key: %v", err)
	}
	err := NewProwlarr(config.Prowlarr{URL: srv.URL, APIKey: "bad"}, nil, nil, log, nil).Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "login failed") {
		t.Fatalf("bad key: %v", err)
	}
}

// A poll asks Prowlarr for exactly the configured categories.
func TestPollCategories(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()["categories"]
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for extra, want := range map[string]string{
		"":                           "2000,5000",
		", categories: [2040, 5040]": "2040,5040",
	} {
		cfg, err := config.Parse([]byte("prowlarr: {url: "+srv.URL+", api_key: k"+extra+"}"), "test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NewProwlarr(*cfg.Prowlarr, nil, nil, log, nil).poll(context.Background()); err != nil {
			t.Fatal(err)
		}
		if s := strings.Join(got, ","); s != want {
			t.Errorf("config %q polled categories %s, want %s", extra, s, want)
		}
	}
}
