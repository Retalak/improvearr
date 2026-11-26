package reload

import (
	"context"
	"log/slog"
	"reflect"
	"sync"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/sources"
)

// ProwlarrRunner runs the Prowlarr poller and restarts it when its settings
// change. A restarted poller does not poll straight away: like a restart of
// improvearr, it waits out the rest of the interval since the last poll.
type ProwlarrRunner struct {
	ctx   context.Context
	eng   *engine.Engine
	state sources.PollState
	log   *slog.Logger
	act   *activity.Log

	mu     sync.Mutex
	cur    *config.Prowlarr
	cancel context.CancelFunc
	done   chan struct{}
	poller *sources.Prowlarr
}

// Poller returns the running poller, or nil when Prowlarr is not configured.
func (p *ProwlarrRunner) Poller() *sources.Prowlarr {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.poller
}

// NewProwlarrRunner creates a runner. Pollers it starts stop when ctx ends.
func NewProwlarrRunner(ctx context.Context, eng *engine.Engine, state sources.PollState, log *slog.Logger, act *activity.Log) *ProwlarrRunner {
	return &ProwlarrRunner{ctx: ctx, eng: eng, state: state, log: log, act: act}
}

// Apply starts, stops or restarts the poller to match cfg (nil = no Prowlarr).
// It does nothing if cfg is unchanged.
func (p *ProwlarrRunner) Apply(cfg *config.Prowlarr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if reflect.DeepEqual(p.cur, cfg) && (cfg == nil || p.done != nil) {
		return
	}
	if p.cancel != nil {
		p.cancel()
		<-p.done
		p.cancel, p.done = nil, nil
	}
	p.poller = nil
	p.cur = nil
	if cfg == nil {
		return
	}
	c := *cfg
	p.cur = &c
	ctx, cancel := context.WithCancel(p.ctx)
	done := make(chan struct{})
	p.cancel, p.done = cancel, done
	poller := sources.NewProwlarr(c, p.eng, p.state, p.log, p.act)
	p.poller = poller
	go func() {
		defer close(done)
		poller.Run(ctx)
	}()
}
