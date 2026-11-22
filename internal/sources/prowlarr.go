// Package sources feeds releases into the engine.
package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/engine"
	"github.com/Retalak/improvearr/internal/store"
)

// Prowlarr polls Prowlarr's search endpoint with an empty query, which returns
// each indexer's latest releases (equivalent to an RSS sync), and routes them by
// Newznab category: 2xxx → Radarr instances, 5xxx → Sonarr instances.
//
// Every poll makes Prowlarr query each indexer live, so the time of the last
// poll is saved and a restart waits out the rest of the interval instead of
// polling straight away.
type Prowlarr struct {
	cfg   config.Prowlarr
	eng   *engine.Engine
	state PollState
	log   *slog.Logger
	act   *activity.Log
	http  *http.Client
	seen  map[string]time.Time
	now   func() time.Time
}

// PollState persists the time of the last poll across restarts. *store.Store
// implements it.
type PollState interface {
	GetTime(ctx context.Context, key string) (time.Time, bool, error)
	SetTime(ctx context.Context, key string, t time.Time) error
}

const lastPollKey = "prowlarr.last_poll"

// NewProwlarr creates the poller. state and act may be nil; without state every
// start polls immediately.
func NewProwlarr(cfg config.Prowlarr, eng *engine.Engine, state PollState, log *slog.Logger, act *activity.Log) *Prowlarr {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &Prowlarr{cfg: cfg, eng: eng, state: state, log: log, act: act,
		http: &http.Client{Timeout: 2 * time.Minute}, seen: map[string]time.Time{}, now: time.Now}
}

type prowlarrRelease struct {
	GUID        string    `json:"guid"`
	Title       string    `json:"title"`
	DownloadURL string    `json:"downloadUrl"`
	MagnetURL   string    `json:"magnetUrl"`
	Protocol    string    `json:"protocol"`
	Indexer     string    `json:"indexer"`
	Size        int64     `json:"size"`
	PublishDate time.Time `json:"publishDate"`
	Categories  []struct {
		ID int `json:"id"`
	} `json:"categories"`
}

func (p *Prowlarr) Run(ctx context.Context) {
	interval := p.cfg.Interval.D()
	if interval < config.MinSafeProwlarrInterval {
		p.log.Warn("prowlarr.interval is short; every poll queries each indexer and may get you rate-limited or banned",
			"interval", interval, "recommended_min", config.MinSafeProwlarrInterval)
		p.act.Printf(activity.Info, "warning: prowlarr.interval is %s; every poll queries each indexer, and polling more often than every %s may get you rate-limited or banned",
			interval, config.MinSafeProwlarrInterval)
	}

	wait := p.firstWait(ctx, interval)
	if wait > 0 {
		next := p.now().Add(wait)
		p.log.Info("waiting for the next Prowlarr poll", "at", next.Format(time.RFC3339), "in", wait.Round(time.Second))
		p.act.Printf(activity.RSS, "next Prowlarr poll at %s (last poll was less than %s ago)", next.Format("15:04:05"), interval)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		start := p.now()
		p.markPolled(ctx, start)
		if err := p.poll(ctx); err != nil && !errors.Is(err, context.Canceled) {
			p.log.Error("prowlarr poll failed", "err", err)
			p.act.Errorf("Prowlarr poll failed: %v", err)
		}
		t.Reset(max(start.Add(interval).Sub(p.now()), 0))
	}
}

// firstWait returns how long to wait before the first poll: the rest of the
// interval since the last saved poll, or zero if there is none or it has passed.
func (p *Prowlarr) firstWait(ctx context.Context, interval time.Duration) time.Duration {
	if p.state == nil {
		return 0
	}
	last, ok, err := p.state.GetTime(ctx, lastPollKey)
	if err != nil {
		p.log.Warn("could not read the last Prowlarr poll time; polling now", "err", err)
		return 0
	}
	if !ok {
		return 0
	}
	// A last poll in the future (clock changed) waits at most one interval.
	return min(max(last.Add(interval).Sub(p.now()), 0), interval)
}

// markPolled saves the poll time before the request is sent, so a poll that
// fails or is cut short by a restart still counts: the indexers may have been hit.
func (p *Prowlarr) markPolled(ctx context.Context, at time.Time) {
	if p.state == nil {
		return
	}
	if err := p.state.SetTime(ctx, lastPollKey, at); err != nil && !errors.Is(err, context.Canceled) {
		p.log.Warn("could not save the Prowlarr poll time", "err", err)
	}
}

func (p *Prowlarr) poll(ctx context.Context) error {
	q := url.Values{"type": {"search"}, "query": {""}, "limit": {"100"}}
	q.Add("categories", "2000")
	q.Add("categories", "5000")
	for _, id := range p.cfg.IndexerIDs {
		q.Add("indexerIds", strconv.Itoa(id))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.URL+"/api/v1/search?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", p.cfg.APIKey)
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("prowlarr search: %s: login failed, check the api_key", resp.Status)
		}
		return fmt.Errorf("prowlarr search: %s", resp.Status)
	}
	var releases []prowlarrRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return err
	}

	// forget GUIDs after a day; the store dedupes anything older
	for k, at := range p.seen {
		if time.Since(at) > 24*time.Hour {
			delete(p.seen, k)
		}
	}
	var fresh, queued int
	failed := map[string]int{}    // instance -> failed submits
	lastErr := map[string]error{} // instance -> last submit error
	for _, r := range releases {
		key := r.GUID + "|" + r.Title
		if _, ok := p.seen[key]; ok {
			continue
		}
		p.seen[key] = time.Now()
		kind, ok := kindFor(r.Categories)
		if !ok {
			continue
		}
		fresh++
		rel := engine.Release{
			Title: r.Title, DownloadURL: r.DownloadURL, MagnetURL: r.MagnetURL, Protocol: r.Protocol,
			Indexer: r.Indexer, Size: r.Size, PublishDate: r.PublishDate, Source: "prowlarr",
		}
		for _, inst := range p.eng.InstancesOfKind(kind) {
			c, err := p.eng.Submit(ctx, inst.Config.Name, rel)
			switch {
			case errors.Is(err, store.ErrDuplicate):
			case err != nil:
				p.log.Warn("submit failed", "instance", inst.Config.Name, "title", r.Title, "err", err)
				failed[inst.Config.Name]++
				lastErr[inst.Config.Name] = err
			case c.Status == store.StatusHeld:
				queued++
			}
		}
	}
	// One line per poll, not per release.
	p.act.Printf(activity.RSS, "polled Prowlarr: %d releases, %d new, %d queued", len(releases), fresh, queued)
	for name, n := range failed {
		p.act.Errorf("%s: %d release(s) from Prowlarr could not be evaluated: %v", name, n, lastErr[name])
	}
	return nil
}

func kindFor(cats []struct {
	ID int `json:"id"`
}) (arr.Kind, bool) {
	for _, c := range cats {
		switch {
		case c.ID >= 5000 && c.ID < 6000:
			return arr.Sonarr, true
		case c.ID >= 2000 && c.ID < 3000:
			return arr.Radarr, true
		}
	}
	return "", false
}
