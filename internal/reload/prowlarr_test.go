package reload

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
)

func prowlarrServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestProwlarrRunnerRestartsOnChange(t *testing.T) {
	a, na := prowlarrServer(t)
	b, nb := prowlarrServer(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := engine.New(nil, nil, nil, nil, log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := NewProwlarrRunner(ctx, eng, nil, log, nil) // no saved state: every start polls at once

	cfg := &config.Prowlarr{URL: a.URL, APIKey: "k", Interval: config.Duration(time.Hour)}
	p.Apply(cfg)
	eventually(t, "first poll", func() bool { return na.Load() == 1 })

	same := *cfg
	p.Apply(&same)
	time.Sleep(50 * time.Millisecond)
	if na.Load() != 1 {
		t.Fatalf("unchanged config restarted the poller (%d polls)", na.Load())
	}

	moved := same
	moved.URL = b.URL
	p.Apply(&moved)
	eventually(t, "poll of the new url", func() bool { return nb.Load() == 1 })

	p.Apply(nil)
	p.mu.Lock()
	running := p.cancel != nil
	p.mu.Unlock()
	if running {
		t.Fatal("poller should be stopped")
	}
}
