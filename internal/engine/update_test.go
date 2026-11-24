package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
)

type countingClient struct {
	*fakeClient
	pings atomic.Int32
}

func (c *countingClient) Ping(ctx context.Context) error {
	c.pings.Add(1)
	return c.fakeClient.Ping(ctx)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSetTickInterval(t *testing.T) {
	h := setup(t, "import", config.Rules{}, nil)
	inst, _ := h.e.Instance("sonarr")
	cc := &countingClient{fakeClient: h.client}
	h.e.Update([]*Instance{inst}, []download.Client{cc}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.e.Run(ctx, time.Hour)
	waitFor(t, "first tick", func() bool { return cc.pings.Load() == 1 })
	h.e.SetTickInterval(10 * time.Millisecond)
	waitFor(t, "ticks at the new interval", func() bool { return cc.pings.Load() >= 3 })
}

// Update while ticks and submissions run; meant for -race.
func TestUpdateDuringTicks(t *testing.T) {
	h := setup(t, "import", config.Rules{}, nil)
	h.submit(t, "Show.S01E02.1080p.WEB-DL")
	inst, _ := h.e.Instance("sonarr")
	ctx := context.Background()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20; i++ {
			h.e.Tick(ctx)
			h.e.CheckConnections(ctx)
		}
	}()
	for i := 0; i < 20; i++ {
		next := *inst
		next.Config.Rules.MaxUpgrades = i
		h.e.Update([]*Instance{&next}, []download.Client{h.client}, nil)
	}
	<-done
	if in, _ := h.e.Instance("sonarr"); in.Config.Rules.MaxUpgrades != 19 {
		t.Fatalf("MaxUpgrades = %d", in.Config.Rules.MaxUpgrades)
	}
}
