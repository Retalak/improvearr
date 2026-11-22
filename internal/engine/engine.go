// Package engine decides whether incoming releases are upgrades, holds them,
// and pushes the best one to Sonarr/Radarr once improvearr's rules allow it.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
	"github.com/Retalak/improvearr/internal/tracearr"
)

// Release is an incoming release from any source (Prowlarr, autobrr, manual).
type Release struct {
	Title       string    `json:"title"`
	DownloadURL string    `json:"downloadUrl"`
	MagnetURL   string    `json:"magnetUrl"`
	Protocol    string    `json:"protocol"` // torrent | usenet
	Indexer     string    `json:"indexer"`
	Size        int64     `json:"size"`
	PublishDate time.Time `json:"publishDate"`
	Source      string    `json:"source"`
}

type Instance struct {
	Config config.ArrInstance
	Client *arr.Client
}

type Engine struct {
	store     *store.Store
	instances map[string]*Instance
	tracearr  *tracearr.Client
	log       *slog.Logger
	now       func() time.Time
}

func New(st *store.Store, insts []*Instance, tr *tracearr.Client, log *slog.Logger) *Engine {
	m := map[string]*Instance{}
	for _, i := range insts {
		m[i.Config.Name] = i
	}
	return &Engine{store: st, instances: m, tracearr: tr, log: log, now: time.Now}
}

func (e *Engine) Instance(name string) (*Instance, bool) { i, ok := e.instances[name]; return i, ok }

// InstancesOfKind returns all configured instances of a kind.
func (e *Engine) InstancesOfKind(k arr.Kind) []*Instance {
	var out []*Instance
	for _, i := range e.instances {
		if i.Client.Kind == k {
			out = append(out, i)
		}
	}
	return out
}

// evaluation is the result of checking a release against an instance's library.
type evaluation struct {
	parsed  *arr.ParsedRelease
	profile *arr.QualityProfile
	missing bool   // no existing file for any item
	reason  string // human-readable decision
	ok      bool   // qualifies as an upgrade under all rules except timing
	current string // label of the existing file(s)
}

func (e *Engine) evaluate(ctx context.Context, inst *Instance, title string) (*evaluation, error) {
	c := inst.Client
	parsed, err := c.Parse(ctx, title)
	if err != nil {
		return nil, err
	}
	ev := &evaluation{parsed: parsed}
	if parsed.Media == nil || len(parsed.Items) == 0 {
		ev.reason = "release does not match anything in " + inst.Config.Name
		return ev, nil
	}
	ev.profile, err = c.QualityProfile(ctx, parsed.Media.QualityProfileID)
	if err != nil {
		return nil, err
	}

	rules := inst.Config.Rules
	withFile := 0
	var reasons, current []string
	for _, item := range parsed.Items {
		if !item.HasFile {
			continue
		}
		withFile++
		f, err := c.File(ctx, item)
		if err != nil {
			return nil, err
		}
		if f == nil {
			withFile--
			continue
		}
		current = append(current, fmt.Sprintf("%s (%d)", f.Quality.Quality.Name, f.CustomFormatScore))
		v := EvaluateUpgrade(ev.profile, f, parsed, rules.MinFormatScoreGain)
		if !v.Upgrade {
			ev.reason = itemLabel(c.Kind, item) + ": " + v.Reason
			ev.current = strings.Join(current, ", ")
			return ev, nil
		}
		if rules.MaxUpgrades > 0 {
			n, err := e.store.UpgradeCount(ctx, inst.Config.Name, item.ID)
			if err != nil {
				return nil, err
			}
			if n >= rules.MaxUpgrades {
				ev.reason = fmt.Sprintf("%s: upgrade limit reached (%d/%d)", itemLabel(c.Kind, item), n, rules.MaxUpgrades)
				ev.current = strings.Join(current, ", ")
				return ev, nil
			}
		}
		reasons = append(reasons, v.Reason)
	}
	ev.current = strings.Join(current, ", ")
	if withFile == 0 {
		ev.missing = true
		ev.reason = "no existing file"
		return ev, nil
	}
	if withFile < len(parsed.Items) {
		// Mixed pack (some episodes missing). Treat as an upgrade only for the
		// episodes with files; the *arr decides on the rest when pushed.
		reasons = append(reasons, fmt.Sprintf("%d of %d episodes missing", len(parsed.Items)-withFile, len(parsed.Items)))
	}
	ev.ok = true
	ev.reason = slices.Compact(reasons)[0]
	if len(reasons) > 1 {
		ev.reason += fmt.Sprintf(" (+%d more)", len(reasons)-1)
	}
	return ev, nil
}

// Submit evaluates a release against one instance and records the outcome.
func (e *Engine) Submit(ctx context.Context, instName string, r Release) (*store.Candidate, error) {
	inst, ok := e.instances[instName]
	if !ok {
		return nil, fmt.Errorf("unknown instance %q", instName)
	}
	if r.Title == "" || (r.DownloadURL == "" && r.MagnetURL == "") {
		return nil, errors.New("release needs a title and a download or magnet url")
	}
	if r.Protocol == "" {
		r.Protocol = "torrent"
	}
	if r.PublishDate.IsZero() {
		r.PublishDate = e.now()
	}
	if seen, err := e.store.Seen(ctx, instName, r.Title, r.Indexer); err != nil || seen {
		return nil, errors.Join(err, store.ErrDuplicate)
	}

	ev, err := e.evaluate(ctx, inst, r.Title)
	if err != nil {
		return nil, err
	}
	now := e.now()
	c := &store.Candidate{
		Instance: instName, Source: r.Source, Title: r.Title, DownloadURL: r.DownloadURL,
		MagnetURL: r.MagnetURL, Protocol: r.Protocol, Indexer: r.Indexer, Size: r.Size,
		PublishDate: r.PublishDate, FirstSeen: now, HoldUntil: now, Reason: ev.reason,
		Quality: ev.parsed.Quality.Quality.Name, Revision: ev.parsed.Quality.Revision.Version,
		FormatScore: ev.parsed.CustomFormatScore, CurrentLabel: ev.current,
	}
	if m := ev.parsed.Media; m != nil {
		c.MediaTitle = m.Title
		for _, it := range ev.parsed.Items {
			c.ItemIDs = append(c.ItemIDs, it.ID)
		}
		c.ItemLabel = itemsLabel(inst.Client.Kind, ev.parsed.Items)
		c.GroupKey = groupKey(instName, c.ItemIDs)
	}
	if ev.profile != nil {
		c.QualityRank = ev.profile.RankOf(ev.parsed.Quality.Quality.ID).Index
	}

	rules := inst.Config.Rules
	switch {
	case ev.ok:
		c.Status = store.StatusHeld
		c.HoldUntil = now.Add(rules.Delay.D())
		// Join an existing hold for the same item(s) so the delay runs from the first release.
		if t, ok, err := e.store.GroupHoldUntil(ctx, c.GroupKey); err != nil {
			return nil, err
		} else if ok {
			c.HoldUntil = t
		}
	case ev.missing && rules.Missing == "passthrough":
		c.Status = store.StatusHeld // pushed on the next tick with no delay or gates
		c.Reason = "missing: passing through to " + instName
		c.GroupKey = "missing:" + c.GroupKey
	default:
		c.Status = store.StatusRejected
		now := now
		c.DecidedAt = &now
	}
	if err := e.store.Insert(ctx, c); err != nil {
		return nil, err
	}
	e.log.Info("release evaluated", "instance", instName, "title", r.Title, "status", c.Status, "reason", c.Reason)
	return c, nil
}

// Run processes due holds every interval until ctx is cancelled.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		e.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick handles every group whose delay has elapsed.
func (e *Engine) Tick(ctx context.Context) {
	groups, err := e.store.DueGroups(ctx, e.now())
	if err != nil {
		e.log.Error("listing due groups", "err", err)
		return
	}
	for _, g := range groups {
		if err := e.processGroup(ctx, g); err != nil {
			e.log.Error("processing group", "group", g, "err", err)
		}
	}
}

// ForcePush pushes one candidate immediately, bypassing delay, schedule and playback gates.
// The release is still re-evaluated and the *arr still makes the final call.
func (e *Engine) ForcePush(ctx context.Context, id int64) (*store.Candidate, error) {
	c, err := e.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.Status != store.StatusHeld {
		return nil, fmt.Errorf("candidate is %s, not held", c.Status)
	}
	inst, ok := e.instances[c.Instance]
	if !ok {
		return nil, fmt.Errorf("unknown instance %q", c.Instance)
	}
	if _, err := e.tryPush(ctx, inst, c, strings.HasPrefix(c.GroupKey, "missing:")); err != nil {
		return nil, err
	}
	return e.store.Get(ctx, id)
}

func (e *Engine) Reject(ctx context.Context, id int64) error {
	return e.store.SetStatus(ctx, id, store.StatusRejected, "rejected manually")
}

func (e *Engine) processGroup(ctx context.Context, group string) error {
	held, err := e.store.Held(ctx, group)
	if err != nil || len(held) == 0 {
		return err
	}
	inst, ok := e.instances[held[0].Instance]
	if !ok {
		for _, c := range held {
			_ = e.store.SetStatus(ctx, c.ID, store.StatusFailed, "instance no longer configured")
		}
		return nil
	}
	missing := strings.HasPrefix(group, "missing:")
	rules := inst.Config.Rules
	now := e.now()

	if !missing {
		if rules.MaxHold > 0 && now.After(held[0].HoldUntil.Add(rules.MaxHold.D())) {
			for _, c := range held {
				_ = e.store.SetStatus(ctx, c.ID, store.StatusExpired, "held longer than max_hold")
			}
			return nil
		}
		if !rules.Schedule.Allows(now) {
			return e.store.SetGroupReason(ctx, group, "waiting: outside the allowed schedule")
		}
		if rules.Playback.Enabled && e.tracearr != nil {
			watching, who, err := e.isPlaying(ctx, inst, held[0], rules.Playback.Scope)
			if err != nil {
				// Fail closed: if we can't tell, don't risk interrupting someone.
				return e.store.SetGroupReason(ctx, group, "waiting: tracearr unavailable: "+err.Error())
			}
			if watching {
				return e.store.SetGroupReason(ctx, group, "waiting: currently being watched by "+who)
			}
		}
	}

	for i := range held {
		pushed, err := e.tryPush(ctx, inst, &held[i], missing)
		if err != nil {
			return err
		}
		if pushed {
			return nil
		}
	}
	return nil
}

// tryPush re-validates and pushes one candidate. It returns true if the *arr accepted it.
func (e *Engine) tryPush(ctx context.Context, inst *Instance, c *store.Candidate, missing bool) (bool, error) {
	if !missing {
		// Library state may have changed while we were holding.
		ev, err := e.evaluate(ctx, inst, c.Title)
		if err != nil {
			_ = e.store.SetStatus(ctx, c.ID, store.StatusFailed, err.Error())
			return false, nil
		}
		if !ev.ok {
			return false, e.store.SetStatus(ctx, c.ID, store.StatusRejected, "no longer an upgrade: "+ev.reason)
		}
	}
	res, err := inst.Client.Push(ctx, arr.PushRelease{
		Title: c.Title, DownloadURL: c.DownloadURL, MagnetURL: c.MagnetURL, Protocol: c.Protocol,
		Indexer: c.Indexer, PublishDate: c.PublishDate, Size: c.Size,
		DownloadClientID: inst.Config.DownloadClientID,
	})
	if err != nil {
		_ = e.store.SetStatus(ctx, c.ID, store.StatusFailed, err.Error())
		return false, nil
	}
	if !res.Approved {
		return false, e.store.SetStatus(ctx, c.ID, store.StatusRejected,
			inst.Config.Name+" rejected: "+strings.Join(res.Rejections, "; "))
	}
	if err := e.store.SetStatus(ctx, c.ID, store.StatusPushed, "pushed to "+inst.Config.Name); err != nil {
		return true, err
	}
	if err := e.store.SupersedeGroup(ctx, c.GroupKey, c.ID); err != nil {
		return true, err
	}
	if !missing {
		if err := e.store.RecordUpgrade(ctx, inst.Config.Name, c.ItemIDs, c.ID); err != nil {
			return true, err
		}
	}
	e.log.Info("release pushed", "instance", inst.Config.Name, "title", c.Title)
	return true, nil
}

// isPlaying asks Tracearr whether the candidate's media is currently being played.
func (e *Engine) isPlaying(ctx context.Context, inst *Instance, c store.Candidate, scope string) (bool, string, error) {
	streams, err := e.tracearr.Streams(ctx)
	if err != nil {
		return false, "", err
	}
	if scope == "any" {
		if len(streams) > 0 {
			return true, streams[0].Username, nil
		}
		return false, "", nil
	}
	// Re-parse to get the media identity (cached profile, cheap call).
	parsed, err := inst.Client.Parse(ctx, c.Title)
	if err != nil {
		return false, "", err
	}
	for _, s := range streams {
		if MatchesStream(inst.Client.Kind, parsed, s, scope) {
			return true, s.Username, nil
		}
	}
	return false, "", nil
}

// MatchesStream reports whether a Tracearr stream is playing the release's media.
func MatchesStream(kind arr.Kind, p *arr.ParsedRelease, s tracearr.Stream, scope string) bool {
	if p.Media == nil {
		return false
	}
	m := p.Media
	switch kind {
	case arr.Radarr:
		if s.MediaType != "movie" {
			return false
		}
		if (m.TmdbID != 0 && s.TmdbID == m.TmdbID) || (m.ImdbID != "" && s.ImdbID == m.ImdbID) {
			return true
		}
		return tracearr.Normalize(s.MediaTitle) == tracearr.Normalize(m.Title) && (s.Year == 0 || s.Year == m.Year)
	default:
		if s.MediaType != "episode" {
			return false
		}
		sameShow := (m.TvdbID != 0 && s.TvdbID == m.TvdbID) ||
			(m.ImdbID != "" && s.ImdbID == m.ImdbID) ||
			tracearr.Normalize(s.ShowTitle) == tracearr.Normalize(m.Title)
		if !sameShow {
			return false
		}
		if scope == "series" {
			return true
		}
		for _, it := range p.Items {
			if it.Season == s.SeasonNumber && it.Episode == s.EpisodeNumber {
				return true
			}
		}
		return false
	}
}

func groupKey(instance string, ids []int) string {
	s := slices.Clone(ids)
	slices.Sort(s)
	parts := make([]string, len(s))
	for i, id := range s {
		parts[i] = strconv.Itoa(id)
	}
	return instance + ":" + strings.Join(parts, ",")
}

func itemLabel(k arr.Kind, it arr.MediaItem) string {
	if k == arr.Sonarr {
		return fmt.Sprintf("S%02dE%02d", it.Season, it.Episode)
	}
	return it.Title
}

func itemsLabel(k arr.Kind, items []arr.MediaItem) string {
	if k == arr.Radarr || len(items) == 0 {
		return ""
	}
	if len(items) == 1 {
		return itemLabel(k, items[0])
	}
	return fmt.Sprintf("%s–%s (%d eps)", itemLabel(k, items[0]), itemLabel(k, items[len(items)-1]), len(items))
}
