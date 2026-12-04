// Package engine decides whether incoming releases are upgrades, holds them,
// and gets the best one into Sonarr/Radarr once improvearr's rules allow it:
// either by downloading it itself and triggering a manual import ("import"
// mode), or by pushing it to the *arr ("push" mode).
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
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

func (i *Instance) importMode() bool { return i.Config.Mode != "push" }

type Engine struct {
	store *store.Store
	comp  atomic.Pointer[components] // replaced as a whole by Update
	log   *slog.Logger
	act   *activity.Log // nil-safe; nil discards
	now   func() time.Time

	interval chan time.Duration // new tick intervals for Run

	lastPurge        time.Time // when old decided releases were last purged
	lastLibraryCheck time.Time // when upgrades were last checked against the libraries

	healthMu sync.Mutex
	health   map[string]error // service name -> error at the last connection check (nil: up)
}

// SetActivity sets the activity log that queue, download, import and error
// events are written to.
func (e *Engine) SetActivity(a *activity.Log) { e.act = a }

// describe names a candidate for the activity log: "sonarr: Show S01E02 — Release.Title".
func describe(c *store.Candidate) string {
	media := strings.TrimSpace(c.MediaTitle + " " + c.ItemLabel)
	if media == "" {
		return c.Instance + ": " + c.Title
	}
	return c.Instance + ": " + media + " — " + c.Title
}

// components are the configured services the engine works with. A set is
// never modified once in use: Update swaps in a new one, so a tick or request
// that already started finishes with the set it began with.
type components struct {
	instances map[string]*Instance
	clients   map[string]download.Client
	clientSeq []download.Client
	tracearr  *tracearr.Client
}

func newComponents(insts []*Instance, clients []download.Client, tr *tracearr.Client) *components {
	c := &components{instances: map[string]*Instance{}, clients: map[string]download.Client{},
		clientSeq: clients, tracearr: tr}
	for _, i := range insts {
		c.instances[i.Config.Name] = i
	}
	for _, dc := range clients {
		c.clients[dc.Name()] = dc
	}
	return c
}

func New(st *store.Store, insts []*Instance, clients []download.Client, tr *tracearr.Client, log *slog.Logger) *Engine {
	e := &Engine{store: st, log: log, now: time.Now, interval: make(chan time.Duration, 1)}
	e.comp.Store(newComponents(insts, clients, tr))
	return e
}

// Update replaces the Sonarr/Radarr instances, download clients and Tracearr
// client, for a config reload. Work already in progress finishes with the old
// set; everything after uses the new one. Instances must not be modified
// after they are passed in.
func (e *Engine) Update(insts []*Instance, clients []download.Client, tr *tracearr.Client) {
	e.comp.Store(newComponents(insts, clients, tr))
}

// SetTickInterval changes how often Run ticks. The next tick is one new
// interval from now.
func (e *Engine) SetTickInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	for {
		select {
		case e.interval <- d:
			return
		default:
			select { // replace a value Run has not picked up yet
			case <-e.interval:
			default:
			}
		}
	}
}

func (e *Engine) c() *components { return e.comp.Load() }

func (e *Engine) Instance(name string) (*Instance, bool) {
	i, ok := e.c().instances[name]
	return i, ok
}

// DownloadClients returns the configured download clients.
func (e *Engine) DownloadClients() []download.Client { return e.c().clientSeq }

// Tracearr returns the Tracearr client, or nil if none is configured.
func (e *Engine) Tracearr() *tracearr.Client { return e.c().tracearr }

// InstancesOfKind returns all configured instances of a kind.
func (e *Engine) InstancesOfKind(k arr.Kind) []*Instance {
	var out []*Instance
	for _, i := range e.c().instances {
		if i.Client.Kind == k {
			out = append(out, i)
		}
	}
	return out
}

// clientFor picks the download client for an instance and protocol.
func (e *Engine) clientFor(inst *Instance, protocol string) download.Client {
	comp := e.c()
	name := inst.Config.TorrentClient
	if protocol == "usenet" {
		name = inst.Config.UsenetClient
	}
	if name != "" {
		return comp.clients[name]
	}
	for _, c := range comp.clientSeq {
		if c.Protocol() == protocol {
			return c
		}
	}
	return nil
}

func (e *Engine) evalOptions(ctx context.Context, inst *Instance) (EvalOptions, error) {
	propers, err := inst.Client.PropersAndRepacks(ctx)
	if err != nil {
		return EvalOptions{}, fmt.Errorf("loading propers and repacks setting: %w", err)
	}
	ignore, refuse := revisionRules(propers, inst.importMode())
	return EvalOptions{
		MinFormatScoreGain:   inst.Config.Rules.MinFormatScoreGain,
		IgnoreUpgradeAllowed: inst.importMode(),
		IgnoreRevisions:      ignore,
		RefuseRepacks:        refuse,
	}, nil
}

// evaluation is the result of checking a release title against an instance's library.
type evaluation struct {
	parsed  *arr.ParsedRelease
	profile *arr.QualityProfile
	missing bool   // no existing or queued file for any item
	reason  string // human-readable decision
	ok      bool   // qualifies as an upgrade under all rules except timing
	current string // label of the existing file(s)
	// upgrades are the item IDs the release is an upgrade for. A season pack in
	// import mode need not upgrade every episode (pack_min_upgrade_percent).
	upgrades []int
	// noFile are the item IDs with no file and nothing in the *arr's queue:
	// importing the release would fill them.
	noFile []int
	// capped are the item IDs at max_upgrades the release would otherwise
	// upgrade, kept for a pack under packs_bypass_max_upgrades: imported along
	// with upgrades, but not counted toward need.
	capped []int
	// pack: the release is a season pack in import mode, whose episodes are
	// imported one by one. Any other release is imported whole or not at all.
	pack bool
	// need is how many of upgrades a pack must keep (pack_min_upgrade_percent);
	// for any other release it is all of them.
	need    int
	repacks []int // those of upgrades for which it is a proper/repack of the existing file
	repack  bool  // the release is a proper/repack for every item in upgrades
	// queued names the *arr's own downloads for the items. The release beats
	// them, but must wait for them to land before it is grabbed.
	queued []string
	// fileQualities are the quality IDs of the existing (or queued) files the
	// release would replace; delay_factor scales the delay by the worst.
	fileQualities []int
	// repackNotPreferred: the release is a newer revision of a file it was judged
	// against, but the *arr doesn't prefer propers/repacks.
	repackNotPreferred bool
}

// status is the reason to show for the release, prefixed with prefix.
func (ev *evaluation) status(prefix string) string {
	return noteRepacks(ev.repackNotPreferred, prefix+ev.reason)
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

	excluded := profileExcluded(inst, parsed.Media.QualityProfileID, ev.profile)
	opts, err := e.evalOptions(ctx, inst)
	if err != nil {
		return nil, err
	}

	// A file the release is judged against: an item's existing file, and any
	// download for it in the *arr's queue.
	type judgedFile struct {
		f      *arr.MediaFile
		what   string // "" or "queued "
		queued string // the queued download's title
	}
	files := map[int][]judgedFile{}
	ids := make([]int, len(parsed.Items))
	for i, item := range parsed.Items {
		ids[i] = item.ID
		f, err := c.File(ctx, item)
		if err != nil {
			return nil, err
		}
		if f != nil {
			files[item.ID] = append(files[item.ID], judgedFile{f: f})
		}
	}
	// The *arr may already be downloading a file for these: a first file, or an
	// upgrade it grabbed itself (it takes propers/repacks even with upgrades off).
	// The release must beat that too, and wait for it to land.
	queue, err := c.Queued(ctx, ids...)
	if err != nil {
		return nil, err
	}
	for _, q := range queue {
		files[q.ItemID] = append(files[q.ItemID], judgedFile{f: q.File(), what: "queued ", queued: q.Title})
	}

	// Judge the release episode by episode. An episode counts as upgraded when
	// the release beats every file it is judged against there.
	compared, missing := 0, 0
	var reasons, failures, current []string
	// A pack's episodes at max_upgrades may still be imported with it
	// (packs_bypass_max_upgrades); they just don't help it qualify.
	bypassLimit := parsed.Pack && inst.importMode() && inst.Config.Rules.PacksBypassMaxUpgrades
	for _, item := range parsed.Items {
		fs := files[item.ID]
		if len(fs) == 0 {
			missing++
			ev.noFile = append(ev.noFile, item.ID)
			continue
		}
		compared++
		upgrade, repack, quals := true, true, []int(nil)
		limit := "" // why max_upgrades blocks it, when bypassLimit lets it through
		var itemReasons []string
		for _, jf := range fs {
			current = append(current, fmt.Sprintf("%s%s (%d)", jf.what, jf.f.Quality.Quality.Name, jf.f.CustomFormatScore))
			ev.current = strings.Join(current, ", ")
			if jf.queued != "" && !slices.Contains(ev.queued, jf.queued) {
				ev.queued = append(ev.queued, jf.queued)
			}
			if !upgrade {
				continue // still list the other files it was judged against
			}
			if excluded != "" { // the profile is the series': it excludes every episode
				ev.reason = excluded
				return ev, nil
			}
			v := EvaluateUpgrade(ev.profile, jf.f, parsed, opts)
			ev.repackNotPreferred = ev.repackNotPreferred || v.RepackNotPreferred
			reason := ""
			if !v.Upgrade {
				reason = jf.what + v.Reason
			} else if reason, err = e.limitReached(ctx, inst, item.ID, v); err != nil {
				return nil, err
			} else if reason != "" && bypassLimit {
				limit, reason = reason, ""
			}
			if reason != "" {
				upgrade = false
				failures = append(failures, prefixItem(c.Kind, parsed.Items, item, reason))
				continue
			}
			itemReasons = append(itemReasons, jf.what+v.Reason)
			repack = repack && v.Repack
			quals = append(quals, jf.f.Quality.Quality.ID)
		}
		if !upgrade {
			continue
		}
		if limit != "" {
			failures = append(failures, prefixItem(c.Kind, parsed.Items, item, limit))
			ev.capped = append(ev.capped, item.ID)
			continue
		}
		reasons = append(reasons, itemReasons...)
		ev.upgrades = append(ev.upgrades, item.ID)
		ev.fileQualities = append(ev.fileQualities, quals...)
		if repack {
			ev.repacks = append(ev.repacks, item.ID)
		}
	}

	if compared == 0 {
		ev.missing = true
		ev.reason = "no existing file"
		return ev, nil
	}
	upgraded := len(ev.upgrades)
	// A season pack's episodes are separate files, imported one by one, so in
	// import mode it may leave some alone. Anything else (one file for several
	// episodes, or a push the *arr judges as a whole) must upgrade them all.
	pack := parsed.Pack && inst.importMode()
	need := compared
	if pack {
		need = packNeed(compared, inst.Config.Rules.PackMinUpgradePercent)
	}
	ev.pack, ev.need = pack, need
	if upgraded < need {
		ev.reason = failures[0]
		if pack && upgraded > 0 {
			ev.reason = fmt.Sprintf("upgrade for only %d of %d episodes (pack_min_upgrade_percent: %d%%); %s",
				upgraded, compared, inst.Config.Rules.PackMinUpgradePercent, failures[0])
		}
		// Only the episodes it would replace are of interest once it qualifies.
		ev.upgrades, ev.capped, ev.repacks, ev.fileQualities = nil, nil, nil, nil
		return ev, nil
	}
	ev.ok = true
	ev.repack = len(ev.repacks) == upgraded
	ev.reason = reasons[0]
	if len(reasons) > 1 {
		ev.reason += fmt.Sprintf(" (+%d more)", len(reasons)-1)
	}
	if missing > 0 {
		ev.reason += fmt.Sprintf("; %d of %d episodes missing", missing, len(parsed.Items))
	}
	if upgraded < compared {
		ev.reason += fmt.Sprintf("; not an upgrade for %d of %d episodes (%s", compared-upgraded, compared, failures[0])
		if len(failures) > 1 {
			ev.reason += fmt.Sprintf(", +%d more", len(failures)-1)
		}
		ev.reason += ")"
	}
	return ev, nil
}

// packNeed is how many of a pack's compared episodes pack_min_upgrade_percent
// requires it to upgrade: pct percent, rounded up, and at least one.
func packNeed(compared, pct int) int {
	return max(1, (compared*pct+99)/100)
}

// queueWaitReason says what a release whose evaluation found queued downloads is waiting for.
func queueWaitReason(inst *Instance, ev *evaluation) string {
	return "waiting: " + inst.Config.Name + " is still downloading " + strings.Join(ev.queued, ", ")
}

// profileExcluded reports why the rules' quality_profiles leave out the
// profile with this ID, or "" if upgrades are enabled for it.
func profileExcluded(inst *Instance, id int, p *arr.QualityProfile) string {
	name := ""
	if p != nil {
		name = p.Name
	}
	if inst.Config.Rules.UpgradesProfile(id, name) {
		return ""
	}
	return fmt.Sprintf("quality profile %q is not in quality_profiles", name)
}

// limitReached reports why max_upgrades blocks the upgrade v of itemID, or "" if it doesn't.
func (e *Engine) limitReached(ctx context.Context, inst *Instance, itemID int, v Verdict) (string, error) {
	rules := inst.Config.Rules
	max := rules.MaxUpgrades
	if max <= 0 || (v.Repack && rules.RepacksBypassMaxUpgrades) {
		return "", nil
	}
	n, err := e.store.UpgradeCount(ctx, inst.Config.Name, itemID, rules.RepacksBypassMaxUpgrades)
	if err != nil || n < max {
		return "", err
	}
	return fmt.Sprintf("upgrade limit reached (%d/%d)", n, max), nil
}

// delayBypass reports why a qualifying release skips the delay, or "" if it
// doesn't. With both delay_bypass_quality and delay_bypass_format_score set,
// the release must meet both.
func delayBypass(rules config.Rules, ev *evaluation) string {
	if rules.Delay <= 0 || (rules.DelayBypassQuality == "" && rules.DelayBypassFormatScore == nil) {
		return ""
	}
	var met []string
	if q := rules.DelayBypassQuality; q != "" {
		if ev.profile == nil {
			return ""
		}
		min := ev.profile.RankOfName(q)
		if !min.Known || ev.profile.RankOf(ev.parsed.Quality.Quality.ID).Index < min.Index {
			return ""
		}
		met = append(met, "quality "+ev.parsed.Quality.Quality.Name+" ≥ "+q)
	}
	if s := rules.DelayBypassFormatScore; s != nil {
		if ev.parsed.CustomFormatScore < *s {
			return ""
		}
		met = append(met, fmt.Sprintf("score %d ≥ %d", ev.parsed.CustomFormatScore, *s))
	}
	return "delay skipped: " + strings.Join(met, ", ")
}

// scaledDelay returns the delay for a qualifying release under delay_factor,
// and the factor if it changed the delay (0 otherwise). The existing file's
// position among the profile's enabled qualities sets it: the top one gets
// the full delay, the bottom one delay × factor, and those between are spaced
// evenly, rounded down to the minute. With several files (a season pack) the
// worst one counts.
func scaledDelay(rules config.Rules, ev *evaluation) (time.Duration, float64) {
	delay, f := rules.Delay.D(), rules.DelayFactor
	if delay <= 0 || f <= 0 || f == 1 || ev.profile == nil || len(ev.fileQualities) == 0 {
		return delay, 0
	}
	pos, n := -1, 0
	for _, id := range ev.fileQualities {
		p, total := ev.profile.Tier(id)
		if pos < 0 || p < pos {
			pos = p
		}
		n = total
	}
	if n < 2 || pos >= n-1 {
		return delay, 0
	}
	mult := f + (1-f)*float64(pos)/float64(n-1)
	// The epsilon keeps float error from rounding an exact minute down.
	mins := math.Floor(delay.Minutes()*mult + 1e-9)
	return time.Duration(mins) * time.Minute, f
}

// Submit evaluates a release against one instance and records the outcome.
func (e *Engine) Submit(ctx context.Context, instName string, r Release) (*store.Candidate, error) {
	inst, ok := e.Instance(instName)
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
		PublishDate: r.PublishDate, FirstSeen: now, HoldUntil: now, StageAt: now, Reason: ev.status(""),
		Quality: ev.parsed.Quality.Quality.Name, Revision: ev.parsed.Quality.Revision.Version,
		FormatScore: ev.parsed.CustomFormatScore, CurrentLabel: ev.current,
	}
	c.Unmatched = ev.parsed.Media == nil || len(ev.parsed.Items) == 0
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
	blockReason, blocked, err := e.store.Blocked(ctx, instName, r.Title)
	if err != nil {
		return nil, err
	}
	if ev.ok && !blocked {
		// Join the hold of any release sharing an item with this one.
		if err := e.joinCluster(ctx, c); err != nil {
			return nil, err
		}
	}
	switch {
	case blocked:
		c.Status, c.Reason = store.StatusRejected, "blocklisted: "+blockReason
	case ev.ok && ev.repack && rules.RepacksSkipDelay:
		// Due now, without starting or joining the group's delay timer; the
		// schedule and playback gates still apply when it is grabbed.
		c.Status, c.SkipDelay = store.StatusHeld, true
		c.Reason += " (skips the delay)"
	case ev.ok:
		c.Status = store.StatusHeld
		if bypass := delayBypass(rules, ev); bypass != "" {
			// The whole group is due now; the best release in it still wins.
			c.Reason += "; " + bypass
			if err := e.store.SetGroupHoldUntil(ctx, c.GroupKey, now); err != nil {
				return nil, err
			}
			break
		}
		delay, factor := scaledDelay(rules, ev)
		c.HoldUntil, c.DelayFactor = now.Add(delay), factor
		// Join the cluster's hold so the delay runs from its first release.
		if t, f, ok, err := e.store.GroupHoldUntil(ctx, c.GroupKey); err != nil {
			return nil, err
		} else if ok {
			c.HoldUntil, c.DelayFactor = t, f
		}
	case ev.missing && rules.Missing == "passthrough":
		c.Status = store.StatusHeld // pushed to the *arr on the next tick with no delay or gates
		c.Reason = "missing: passing through to " + instName
		c.GroupKey = "missing:" + c.GroupKey
	default:
		c.Status = store.StatusRejected
		c.DecidedAt = &now
	}
	waiting := c.Status == store.StatusHeld && len(ev.queued) > 0
	if waiting {
		c.Reason += "; grabbed once " + instName + "'s download of " + strings.Join(ev.queued, ", ") + " lands"
	}
	if err := e.store.Insert(ctx, c); err != nil {
		return nil, err
	}
	if waiting {
		if _, err := e.store.StartQueueWait(ctx, c.GroupKey, now); err != nil {
			return nil, err
		}
	}
	e.log.Info("release evaluated", "instance", instName, "title", r.Title, "status", c.Status, "reason", c.Reason)
	// Only releases that join the queue are worth a line; rejections are most of
	// what the sources send and would flood the log.
	if c.Status == store.StatusHeld {
		e.act.Printf(activity.Queued, "%s (from %s; %s; %s %d; due %s)", describe(c), c.Source, c.Reason,
			c.Quality, c.FormatScore, c.HoldUntil.Format("2006-01-02 15:04"))
	}
	return c, nil
}

// joinCluster sets c's group key to that of the cluster it belongs to: the
// held and in-flight releases sharing an item with it, merging their groups if
// c is the first to link them. With none, c starts a cluster of its own.
func (e *Engine) joinCluster(ctx context.Context, c *store.Candidate) error {
	related, err := e.store.RelatedGroups(ctx, c.Instance, c.ItemIDs)
	if err != nil {
		return err
	}
	if len(related) == 0 {
		c.GroupKey, err = e.store.FreeGroupKey(ctx, c.GroupKey)
		return err
	}
	c.GroupKey = related[0]
	return e.store.MergeGroups(ctx, related[0], related[1:])
}

// Run processes holds and in-flight downloads every interval until ctx is cancelled.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		e.CheckConnections(ctx)
		e.Tick(ctx)
		e.PurgeOld(ctx)
		e.PurgeRemoved(ctx)
		if !e.waitTick(ctx, t) {
			return
		}
	}
}

// waitTick waits for the next tick. A new interval from SetTickInterval
// restarts the wait. It returns false once ctx ends.
func (e *Engine) waitTick(ctx context.Context, t *time.Ticker) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		case d := <-e.interval:
			t.Reset(d)
			e.log.Info("tick interval changed", "interval", d)
		}
	}
}

// Retention is how long releases in a final status other than imported or
// pushed are kept in the database.
const Retention = 30 * 24 * time.Hour

// UnmatchedRetention is how long releases that matched nothing in the *arr
// are kept. They are most of what the sources send; while kept, they are
// recognised as already seen without asking the *arr again.
const UnmatchedRetention = 7 * 24 * time.Hour

// purgeEvery is how often PurgeOld actually runs; calls in between do nothing.
const purgeEvery = time.Hour

// PurgeOld deletes releases that reached a final status more than Retention
// ago (UnmatchedRetention for unmatched releases). It runs at most once per purgeEvery.
func (e *Engine) PurgeOld(ctx context.Context) {
	now := e.now()
	if !e.lastPurge.IsZero() && now.Sub(e.lastPurge) < purgeEvery {
		return
	}
	e.lastPurge = now
	matched, unmatched, err := e.store.PurgeDecided(ctx, now.Add(-Retention), now.Add(-UnmatchedRetention))
	if err != nil {
		e.log.Error("purging old releases", "err", err)
		e.act.Errorf("purging old releases: %v", err)
		return
	}
	if matched > 0 {
		e.log.Info("purged old releases", "count", matched, "older_than", Retention)
		e.act.Printf(activity.Info, "removed %d release(s) decided more than %s ago", matched, days(Retention))
	}
	if unmatched > 0 {
		e.log.Info("purged old unmatched releases", "count", unmatched, "older_than", UnmatchedRetention)
		e.act.Printf(activity.Info, "removed %d unmatched release(s) decided more than %s ago", unmatched, days(UnmatchedRetention))
	}
}

// days formats a whole-day duration as "N days".
func days(d time.Duration) string {
	return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
}

// libraryCheckEvery is how often PurgeRemoved actually runs.
const libraryCheckEvery = 24 * time.Hour

// PurgeRemoved deletes imported and pushed releases whose media is no longer
// in the *arr: every episode (Sonarr) or the movie (Radarr) they cover must be
// gone. It runs at most once per libraryCheckEvery. An instance that does not
// answer, or any error other than "not found", leaves its releases in place.
func (e *Engine) PurgeRemoved(ctx context.Context) {
	now := e.now()
	if !e.lastLibraryCheck.IsZero() && now.Sub(e.lastLibraryCheck) < libraryCheckEvery {
		return
	}
	e.lastLibraryCheck = now
	for _, inst := range e.c().instances {
		n, err := e.purgeRemovedFrom(ctx, inst)
		if err != nil {
			e.log.Error("checking upgrades against library", "instance", inst.Config.Name, "err", err)
			e.act.Errorf("%s: checking upgraded releases against the library: %v", inst.Config.Name, err)
		}
		if n > 0 {
			e.log.Info("purged upgrades for removed media", "instance", inst.Config.Name, "count", n)
			e.act.Printf(activity.Info, "%s: removed %d upgraded release(s) whose show or movie is no longer in the library",
				inst.Config.Name, n)
		}
	}
}

func (e *Engine) purgeRemovedFrom(ctx context.Context, inst *Instance) (int, error) {
	cs, err := e.store.Upgraded(ctx, inst.Config.Name)
	if err != nil || len(cs) == 0 {
		return 0, err
	}
	// A wrong base URL can answer 404 for everything; only trust 404s from an
	// *arr that answers its status endpoint.
	if err := inst.Client.Ping(ctx); err != nil {
		return 0, err
	}
	exists := map[int]bool{}
	removed := 0
	for i := range cs {
		c := &cs[i]
		if len(c.ItemIDs) == 0 {
			continue
		}
		gone := true
		for _, id := range c.ItemIDs {
			present, ok := exists[id]
			if !ok {
				if present, err = inst.Client.ItemExists(ctx, id); err != nil {
					return removed, err
				}
				exists[id] = present
			}
			if present {
				gone = false
				break
			}
		}
		if !gone {
			continue
		}
		if err := e.store.DeleteUpgraded(ctx, c.ID); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Tick advances every in-flight release, then handles holds whose delay has elapsed.
func (e *Engine) Tick(ctx context.Context) {
	inflight, err := e.store.InFlight(ctx)
	if err != nil {
		e.log.Error("listing in-flight releases", "err", err)
		e.act.Errorf("listing in-flight releases: %v", err)
	}
	for i := range inflight {
		if err := e.advance(ctx, &inflight[i], false); err != nil {
			e.log.Error("advancing release", "title", inflight[i].Title, "err", err)
			e.act.Errorf("%s: %v", describe(&inflight[i]), err)
		}
	}
	groups, err := e.store.DueGroups(ctx, e.now())
	if err != nil {
		e.log.Error("listing due groups", "err", err)
		e.act.Errorf("listing due holds: %v", err)
		return
	}
	for _, g := range groups {
		if err := e.processGroup(ctx, g); err != nil {
			e.log.Error("processing group", "group", g, "err", err)
			e.act.Errorf("processing queued releases for %s: %v", g, err)
		}
	}
}

// Force moves one candidate on immediately, bypassing delay, schedule and
// playback gates: a held release is grabbed, a downloaded one is imported.
// Upgrade checks still apply, and in push mode the *arr makes the final call.
//
// Forcing works in dry run too: it is the way to test one release for real.
// Only the forced step runs; a manually grabbed release still stops before
// importing until "Import now" is used.
func (e *Engine) Force(ctx context.Context, id int64) (*store.Candidate, error) {
	c, err := e.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	inst, ok := e.Instance(c.Instance)
	if !ok {
		return nil, fmt.Errorf("unknown instance %q", c.Instance)
	}
	switch c.Status {
	case store.StatusHeld:
		inflight, err := e.store.GroupInFlight(ctx, c.GroupKey)
		if err != nil {
			return nil, err
		}
		if overlaps(itemsOf(inflight), c.ItemIDs) {
			return nil, errors.New("another release for this item is already in flight")
		}
		c.Manual = true // saved by grab
		if _, err := e.grab(ctx, inst, c, strings.HasPrefix(c.GroupKey, "missing:")); err != nil {
			return nil, err
		}
	case store.StatusDownloaded:
		c.Manual = true // saved by startImport
		if err := e.advance(ctx, c, true); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("candidate is %s; only held or downloaded releases can be forced", c.Status)
	}
	return e.store.Get(ctx, id)
}

// Reject drops a candidate. A download improvearr already started stays in the
// client unless reject_action is "delete".
func (e *Engine) Reject(ctx context.Context, id int64) error {
	c, err := e.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if c.Status == store.StatusImporting || c.Status.Terminal() {
		return fmt.Errorf("candidate is %s and cannot be rejected", c.Status)
	}
	if inst, ok := e.Instance(c.Instance); ok && inst.Config.Rules.RejectAction == config.RejectDelete {
		e.removeDownload(ctx, c, true)
	}
	e.decide(c, store.StatusRejected, "rejected manually")
	e.act.Printf(activity.Info, "%s rejected manually", describe(c))
	return e.store.Save(ctx, c)
}

// isPlaying asks Tracearr whether the candidate's media is currently being played.
func (e *Engine) isPlaying(ctx context.Context, inst *Instance, c *store.Candidate) (bool, string, error) {
	tr := e.Tracearr()
	if tr == nil {
		return false, "", errors.New("tracearr is not configured")
	}
	streams, err := tr.Streams(ctx)
	if err != nil {
		return false, "", err
	}
	scope := inst.Config.Rules.Playback.Scope
	if scope == "any" {
		if len(streams) > 0 {
			return true, streams[0].Username, nil
		}
		return false, "", nil
	}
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

// prefixItem names the item a reason applies to, but only for multi-episode
// releases: for a single movie or episode the Media column already says which.
func prefixItem(k arr.Kind, items []arr.MediaItem, it arr.MediaItem, reason string) string {
	if len(items) < 2 {
		return reason
	}
	return itemLabel(k, it) + ": " + reason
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
