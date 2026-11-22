package sources

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
