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
type Prowlarr struct {
	cfg  config.Prowlarr
	eng  *engine.Engine
	log  *slog.Logger
	act  *activity.Log
	http *http.Client
	seen map[string]time.Time
}

// NewProwlarr creates the poller. act may be nil.
func NewProwlarr(cfg config.Prowlarr, eng *engine.Engine, log *slog.Logger, act *activity.Log) *Prowlarr {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &Prowlarr{cfg: cfg, eng: eng, log: log, act: act, http: &http.Client{Timeout: 2 * time.Minute}, seen: map[string]time.Time{}}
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
	t := time.NewTicker(p.cfg.Interval.D())
	defer t.Stop()
	for {
		if err := p.poll(ctx); err != nil && !errors.Is(err, context.Canceled) {
			p.log.Error("prowlarr poll failed", "err", err)
			p.act.Errorf("prowlarr", "Prowlarr poll failed: %v", err)
		} else if err == nil {
			p.act.Resolved("prowlarr")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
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
		// Throttled per instance: if the *arr is down every poll would say so.
		p.act.Errorf("prowlarr-submit:"+name, "%s: %d release(s) from Prowlarr could not be evaluated: %v", name, n, lastErr[name])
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
