package engine

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/loginguard"
)

// connectionTimeout bounds each connection check, so an unreachable host
// cannot hold up the tick for long.
const connectionTimeout = 15 * time.Second

// service is something improvearr connects to.
type service struct {
	name string // e.g. "sonarr (sonarr)", "qbittorrent (download client)"
	ping func(context.Context) error
}

func (e *Engine) services() []service {
	comp := e.c()
	var out []service
	for _, in := range comp.instances {
		out = append(out, service{name: in.Config.Name + " (" + string(in.Client.Kind) + ")", ping: in.Client.Ping})
	}
	for _, c := range comp.clientSeq {
		out = append(out, service{name: c.Name() + " (download client)", ping: c.Ping})
	}
	if tr := comp.tracearr; tr != nil {
		out = append(out, service{name: "Tracearr", ping: tr.Ping})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// CheckConnections connects to every Sonarr/Radarr instance, download client
// and Tracearr, and writes each failure to the activity log as it occurs (on
// every check while a service stays down), so connection and login problems
// show up even when nothing is downloading or importing. A rejected login is
// logged once: its client stops contacting the service until the config
// changes or improvearr restarts. Recoveries, and the first successful check
// after start-up, are logged as INFO.
func (e *Engine) CheckConnections(ctx context.Context) {
	svcs := e.services()
	errs := make([]error, len(svcs))
	var wg sync.WaitGroup
	for i, s := range svcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, connectionTimeout)
			defer cancel()
			errs[i] = s.ping(cctx)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return // shutting down
	}

	e.healthMu.Lock()
	defer e.healthMu.Unlock()
	first := e.health == nil
	prev := e.health
	// Rebuilt each check, so a service removed by a config reload is forgotten.
	e.health = make(map[string]error, len(svcs))
	var connected []string
	for i, s := range svcs {
		err := errs[i]
		prevErr, seen := prev[s.name]
		e.health[s.name] = err
		switch {
		case err != nil && err == prevErr && errors.Is(err, loginguard.ErrSuspended):
			// Already logged, and this client is not retrying. A client rebuilt
			// by a config reload reports a new error, so it is logged again.
		case err != nil:
			e.log.Warn("connection check failed", "service", s.name, "err", err)
			e.act.Errorf("%s", connectionError(s.name, err))
		case first || !seen:
			connected = append(connected, s.name)
		case prevErr != nil:
			e.act.Printf(activity.Info, "connected to %s again", s.name)
		}
	}
	if len(connected) > 0 {
		e.act.Printf(activity.Info, "connected to %s", strings.Join(connected, ", "))
	}
}

// connectionError says whether a failure was reaching the service at all, a
// login problem, or an error from the service itself.
func connectionError(name string, err error) string {
	msg := err.Error()
	var uerr *url.Error
	switch {
	case strings.Contains(msg, "login failed"):
		return "login to " + name + " failed: " + msg
	case errors.As(err, &uerr), errors.Is(err, context.DeadlineExceeded):
		return "cannot connect to " + name + ": " + msg
	default:
		return name + " returned an error: " + msg
	}
}
