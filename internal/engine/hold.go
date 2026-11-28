package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/store"
)

// processGroup handles a group of held releases whose delay has elapsed: the
// releases of a cluster, which share an item with each other (a season pack
// and single episodes from it, say). Only the releases that are due take part:
// a proper/repack queued with repacks_skip_delay can be due while the rest of
// its group still waits.
//
// In import mode the releases are chosen episode by episode (grabPerItem).
// Otherwise (push mode, missing passthrough) they are tried best first, and
// each one that is grabbed claims its items for the rest of the round: due
// releases whose items it covers are superseded, and the others it shares an
// item with wait for it to finish, then are re-checked against the result.
// Releases sharing nothing with those grabbed or in flight are grabbed too.
func (e *Engine) processGroup(ctx context.Context, group string) error {
	held, err := e.dueHeld(ctx, group)
	if err != nil || len(held) == 0 {
		return err
	}
	now := e.now()
	inst, ok := e.Instance(held[0].Instance)
	if !ok {
		for _, c := range held {
			_ = e.store.SetStatus(ctx, c.ID, store.StatusFailed, "instance no longer configured")
		}
		e.act.Errorf("%d queued release(s) for %s failed: instance no longer configured", len(held), held[0].Instance)
		return nil
	}
	inflight, err := e.store.GroupInFlight(ctx, group)
	if err != nil {
		return err
	}
	claimed := itemsOf(inflight)
	missing := strings.HasPrefix(group, "missing:")
	perItem := !missing && inst.importMode() // see grabPerItem; otherwise whole releases take turns
	if !perItem && !slices.ContainsFunc(held, func(c store.Candidate) bool { return !overlaps(claimed, c.ItemIDs) }) {
		// Wait for the in-flight releases to finish; these are re-evaluated against the result.
		return e.store.SetGroupReason(ctx, group, waitingInFlight, now)
	}

	rules := inst.Config.Rules

	if !missing {
		// Before max_hold: time spent waiting on the *arr's queue doesn't count.
		if waiting, err := e.queueWait(ctx, inst, group, held); err != nil || waiting {
			return err
		}
		if held, err = e.dueHeld(ctx, group); err != nil || len(held) == 0 {
			return err
		}
		// In dry run nothing expires: releases are held for as long as it is on.
		// Releases sharing the group's delay timer expire together; one that
		// skipped the delay expires on its own deadline.
		if !inst.Config.DryRun && rules.MaxHold > 0 {
			var kept, expired []store.Candidate
			for _, c := range held {
				// Time spent waiting on another release of the group doesn't count.
				at := now
				if !c.InflightWait.IsZero() && c.InflightWait.Before(now) {
					at = c.InflightWait
				}
				if at.After(c.HoldUntil.Add(rules.MaxHold.D())) {
					_ = e.store.SetStatus(ctx, c.ID, store.StatusExpired, "held longer than max_hold")
					expired = append(expired, c)
				} else {
					kept = append(kept, c)
				}
			}
			if len(expired) > 0 {
				e.act.Printf(activity.Info, "%s expired with %d other queued release(s): held longer than max_hold",
					describe(&expired[0]), len(expired)-1)
			}
			if held = kept; len(held) == 0 {
				return nil
			}
		}
		// In import mode only the download is gated here; schedule/playback for the
		// import itself are checked once the download finishes. In push mode the
		// push *is* the import trigger, so every gate applies now.
		scheduleGated := rules.Schedule.GatesDownload() || (!inst.importMode() && rules.Schedule.GatesImport())
		if scheduleGated && !rules.Schedule.Allows(now) {
			return e.store.SetGroupReason(ctx, group, "waiting: outside the allowed schedule", now)
		}
	}

	if perItem {
		return e.grabPerItem(ctx, inst, held, inflight)
	}
	if !missing {
		held = pushOrder(held)
	}
	if inst.Config.DryRun {
		return e.dryRunMark(ctx, inst, held, missing, claimed)
	}

	covered := map[int64]bool{} // superseded this round by a release that was grabbed
	var pushed []string
	for i := range held {
		c := &held[i]
		if covered[c.ID] {
			continue
		}
		if overlaps(claimed, c.ItemIDs) {
			if err := e.setReason(ctx, c, waitingInFlight); err != nil {
				return err
			}
			continue
		}
		if wait := e.pushPlaybackWait(ctx, inst, c, missing); wait != "" {
			if err := e.setReason(ctx, c, wait); err != nil {
				return err
			}
			continue
		}
		done, err := e.grab(ctx, inst, c, missing)
		if errors.Is(err, errQueueWait) {
			return nil
		}
		if err != nil {
			return err
		}
		if !done {
			continue
		}
		pushed = append(pushed, c.Title)
		for id := range itemsOf([]store.Candidate{*c}) {
			claimed[id] = true
		}
		for _, o := range held[i+1:] {
			if covers(c.ItemIDs, o.ItemIDs) {
				covered[o.ID] = true
			}
		}
	}
	if missing || len(pushed) == 0 {
		return nil
	}
	// A pushed release is the *arr's to download. The releases left that share
	// an episode with it wait until it has left the *arr's queue, then are
	// re-checked against the result.
	for _, c := range held {
		if !covered[c.ID] && overlaps(claimed, c.ItemIDs) {
			if _, err := e.store.StartQueueWait(ctx, group, now); err != nil {
				return err
			}
			return e.store.SetGroupReason(ctx, group, queueWaitReason(inst, &evaluation{queued: pushed}), now)
		}
	}
	return nil
}

// pushOrder orders a push-mode group's due releases for processGroup. A
// release is pushed whole, so the first to go is the one covering the most
// episodes among those that are the best (or tied for best) for every episode
// they cover; any others like it that share no episode with it follow. The
// rest keep store.Held's order (best first).
func pushOrder(held []store.Candidate) []store.Candidate {
	better := func(a, b *store.Candidate) int { // >0: a ranks above b
		if a.QualityRank != b.QualityRank {
			return a.QualityRank - b.QualityRank
		}
		if a.FormatScore != b.FormatScore {
			return a.FormatScore - b.FormatScore
		}
		return a.Revision - b.Revision
	}
	best := map[int]*store.Candidate{} // episode -> best release covering it
	for i := range held {
		for _, id := range held[i].ItemIDs {
			if b := best[id]; b == nil || better(&held[i], b) > 0 {
				best[id] = &held[i]
			}
		}
	}
	var top, rest []store.Candidate
	for i := range held {
		c := &held[i]
		if slices.ContainsFunc(c.ItemIDs, func(id int) bool { return better(best[id], c) > 0 }) {
			rest = append(rest, *c)
		} else {
			top = append(top, *c)
		}
	}
	slices.SortStableFunc(top, func(a, b store.Candidate) int { return len(b.ItemIDs) - len(a.ItemIDs) })
	return append(top, rest...)
}

// pushPlaybackWait applies the playback gate to a release about to be pushed
// (in push mode the push is the import), returning why it must wait, or "".
// In import mode the gate is checked before the import instead.
func (e *Engine) pushPlaybackWait(ctx context.Context, inst *Instance, c *store.Candidate, missing bool) string {
	if missing || inst.importMode() || !inst.Config.Rules.Playback.Enabled || e.Tracearr() == nil {
		return ""
	}
	watching, who, err := e.isPlaying(ctx, inst, c)
	if err != nil {
		e.act.Errorf("%s: tracearr unavailable: %v", describe(c), err)
		return "waiting: tracearr unavailable: " + err.Error()
	}
	if watching {
		return "waiting: currently being watched by " + who
	}
	return ""
}

// waitingInFlight is the reason of a held release waiting for another release
// for some of the same items to finish.
const waitingInFlight = "waiting: another release for this item is in flight"

// setReason saves a held candidate's reason if it changed.
func (e *Engine) setReason(ctx context.Context, c *store.Candidate, reason string) error {
	if c.Reason == reason {
		return nil
	}
	c.Reason = reason
	return e.store.Save(ctx, c)
}

// itemsOf returns the set of item IDs the candidates are to import (see
// store.Candidate.Owned).
func itemsOf(cs []store.Candidate) map[int]bool {
	set := map[int]bool{}
	for _, c := range cs {
		for _, id := range c.Owned() {
			set[id] = true
		}
	}
	return set
}

// overlaps reports whether any of ids is in set.
func overlaps(set map[int]bool, ids []int) bool {
	return slices.ContainsFunc(ids, func(id int) bool { return set[id] })
}

// covers reports whether every one of ids is among winner.
func covers(winner, ids []int) bool {
	return !slices.ContainsFunc(ids, func(id int) bool { return !slices.Contains(winner, id) })
}

// grab re-validates one held candidate and starts it: a download in import
// mode, or a push in push mode (and always for missing passthrough). It returns
// true once the candidate is on its way.
func (e *Engine) grab(ctx context.Context, inst *Instance, c *store.Candidate, missing bool) (bool, error) {
	var ev *evaluation
	if !missing {
		var err error
		if ev, err = e.recheck(ctx, inst, c, ""); err != nil || ev == nil {
			return false, err
		}
	}
	return e.begin(ctx, inst, c, missing, ev)
}

// recheck evaluates a held candidate again before it is grabbed, since the
// library may have changed while it was held. It returns nil if the candidate
// is no longer an upgrade or could not be checked (it is then saved as
// rejected or failed), and errQueueWait if its group must now wait for the
// *arr's own download of an item. importedBy names a release of its group
// imported meanwhile for some of its items: if the candidate is no longer an
// upgrade, it is saved as superseded by that release instead of rejected.
func (e *Engine) recheck(ctx context.Context, inst *Instance, c *store.Candidate, importedBy string) (*evaluation, error) {
	ev, err := e.evaluate(ctx, inst, c.Title)
	if err != nil {
		c.Status, c.Reason = store.StatusFailed, err.Error()
		e.act.Errorf("%s: re-checking before grab failed: %v", describe(c), err)
		return nil, e.store.Save(ctx, c)
	}
	if ev.ok && len(ev.queued) > 0 && !c.Manual {
		// The *arr started (another) first download for the item meanwhile.
		return nil, e.startQueueWait(ctx, inst, c, ev)
	}
	if !ev.ok && importedBy != "" {
		c.Status, c.Reason = store.StatusSuperseded, ev.status("a better release was imported: "+importedBy+"; ")
		e.act.Printf(activity.Info, "%s dropped from the queue: %s", describe(c), c.Reason)
		return nil, e.store.Save(ctx, c)
	}
	if !ev.ok {
		c.Status, c.Reason = store.StatusRejected, ev.status("no longer an upgrade: ")
		e.act.Printf(activity.Info, "%s dropped from the queue: %s", describe(c), c.Reason)
		return nil, e.store.Save(ctx, c)
	}
	return ev, nil
}

// begin starts a checked candidate (ev is nil for missing passthrough): a
// push, or a download into improvearr's own category. It returns true once the
// candidate is on its way. Unless the candidate's owned items were chosen with
// the rest of its group (OwnedIDs set), the releases it covers are superseded.
func (e *Engine) begin(ctx context.Context, inst *Instance, c *store.Candidate, missing bool, ev *evaluation) (bool, error) {
	if missing || !inst.importMode() {
		var upgrades, repacks []int
		if ev != nil {
			upgrades, repacks = ev.upgrades, ev.repacks
		}
		return e.push(ctx, inst, c, missing, upgrades, repacks)
	}

	client := e.clientFor(inst, c.Protocol)
	if client == nil {
		e.decide(c, store.StatusFailed, "no download client configured for "+c.Protocol)
		c.DownloadFailed = true
		e.act.Errorf("%s: %s", describe(c), c.Reason)
		return false, e.store.Save(ctx, c)
	}
	id, err := client.Add(ctx, download.Release{Title: c.Title, DownloadURL: c.DownloadURL, MagnetURL: c.MagnetURL})
	if errors.Is(err, download.ErrAlreadyInClient) {
		// Not a download failure: the release is fine, but someone else has it.
		e.decide(c, store.StatusRejected, err.Error()+" (probably "+inst.Config.Name+"'s own download)")
		e.act.Printf(activity.Info, "%s: %s", describe(c), c.Reason)
		return false, e.store.Save(ctx, c)
	}
	if err != nil {
		e.decide(c, store.StatusFailed, "sending to "+client.Name()+": "+err.Error())
		c.DownloadFailed = true
		e.act.Errorf("%s: %s", describe(c), c.Reason)
		return false, e.store.Save(ctx, c)
	}
	c.Status, c.Reason = store.StatusDownloading, "downloading via "+client.Name()
	c.DownloadClient, c.DownloadID, c.StageAt, c.Progress = client.Name(), id, e.now(), 0
	if err := e.store.Save(ctx, c); err != nil {
		return true, err
	}
	e.log.Info("download started", "instance", inst.Config.Name, "title", c.Title, "client", client.Name())
	e.act.Printf(activity.Active, "%s download started via %s%s%s", describe(c), client.Name(), ownedNote(c), manualTag(c))
	if c.OwnedIDs != nil {
		return true, nil
	}
	return true, e.supersede(ctx, c)
}

// ownedNote says which of a release's items it is to import, when that is not all of them.
func ownedNote(c *store.Candidate) string {
	if c.OwnedIDs == nil || len(c.OwnedIDs) >= len(c.ItemIDs) {
		return ""
	}
	if c.OwnedLabel != "" {
		return fmt.Sprintf(" for %s (%d of its %d episodes)", c.OwnedLabel, len(c.OwnedIDs), len(c.ItemIDs))
	}
	return fmt.Sprintf(" for %d of its %d episodes", len(c.OwnedIDs), len(c.ItemIDs))
}

// pushPickup is how long after a push an empty *arr queue still counts as
// the pushed release not having shown up yet.
const pushPickup = 3 * time.Minute

// errQueueWait stops a group's grab: it now waits on the *arr's own download.
var errQueueWait = errors.New("waiting on the *arr's queue")

// dueHeld returns a group's held candidates whose delay has elapsed, best first.
func (e *Engine) dueHeld(ctx context.Context, group string) ([]store.Candidate, error) {
	all, err := e.store.Held(ctx, group)
	if err != nil {
		return nil, err
	}
	now := e.now()
	var held []store.Candidate
	for _, c := range all {
		if !c.HoldUntil.After(now) {
			held = append(held, c)
		}
	}
	return held, nil
}

// startQueueWait puts c's group on hold until the *arr's queued download for
// its item(s) lands, and returns errQueueWait.
func (e *Engine) startQueueWait(ctx context.Context, inst *Instance, c *store.Candidate, ev *evaluation) error {
	now := e.now()
	started, err := e.store.StartQueueWait(ctx, c.GroupKey, now)
	if err != nil {
		return err
	}
	reason := queueWaitReason(inst, ev)
	if err := e.store.SetGroupReason(ctx, c.GroupKey, reason, now); err != nil {
		return err
	}
	if started {
		e.act.Printf(activity.Info, "%s %s", describe(c), reason)
	}
	return errQueueWait
}

// queueWait reports whether a group must keep waiting for the *arr's own
// download of one of its items. Once that download is gone from the
// queue (imported, failed or removed), the wait ends: max_hold resumes where
// it paused, and the releases are re-checked against whatever file there is.
func (e *Engine) queueWait(ctx context.Context, inst *Instance, group string, held []store.Candidate) (bool, error) {
	waiting, err := e.store.QueueWaiting(ctx, group)
	if err != nil || !waiting {
		return false, err
	}
	var ids []int
	for id := range itemsOf(held) {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	queue, err := inst.Client.Queued(ctx, ids...)
	if err != nil {
		return false, fmt.Errorf("checking %s's queue: %w", inst.Config.Name, err)
	}
	now := e.now()
	if len(queue) > 0 {
		var titles []string
		for _, q := range queue {
			if !slices.Contains(titles, q.Title) {
				titles = append(titles, q.Title)
			}
		}
		return true, e.store.SetGroupReason(ctx, group, queueWaitReason(inst, &evaluation{queued: titles}), now)
	}
	// A release just pushed can take a minute to show in the *arr's queue
	// (it refreshes its downloads about once a minute): an empty queue right
	// after a push doesn't mean it has landed.
	if title, ok, err := e.store.RecentlyPushed(ctx, group, now.Add(-pushPickup)); err != nil {
		return false, err
	} else if ok {
		return true, e.store.SetGroupReason(ctx, group, "waiting: "+inst.Config.Name+" is picking up "+title, now)
	}
	if err := e.store.EndQueueWait(ctx, group, now); err != nil {
		return false, err
	}
	e.act.Printf(activity.Info, "%s: %s's download finished; re-checking %d queued release(s)",
		describe(&held[0]), inst.Config.Name, len(held))
	return false, nil
}

// supersede marks the releases in c's group that c covers (all their items
// are among c's) as superseded, now that c is on its way. A forced release
// beats all of them; otherwise releases still waiting out their delay stay
// held and are re-checked against the result later.
func (e *Engine) supersede(ctx context.Context, c *store.Candidate) error {
	reason := "a better release was chosen: " + c.Title
	if c.Manual {
		return e.store.SupersedeCovered(ctx, c.GroupKey, c.ID, c.Owned(), nil, reason)
	}
	now := e.now()
	return e.store.SupersedeCovered(ctx, c.GroupKey, c.ID, c.Owned(), &now, reason)
}

// push hands a release to the *arr's /release/push endpoint; upgrades are the
// item IDs it is an upgrade for, and repacks those it is a proper/repack for.
func (e *Engine) push(ctx context.Context, inst *Instance, c *store.Candidate, missing bool, upgrades, repacks []int) (bool, error) {
	res, err := inst.Client.Push(ctx, arr.PushRelease{
		Title: c.Title, DownloadURL: c.DownloadURL, MagnetURL: c.MagnetURL, Protocol: c.Protocol,
		Indexer: c.Indexer, PublishDate: c.PublishDate, Size: c.Size,
		DownloadClientID: inst.Config.DownloadClientID,
	})
	if err != nil {
		c.Status, c.Reason = store.StatusFailed, err.Error()
		e.act.Errorf("%s: push failed: %v", describe(c), err)
		return false, e.store.Save(ctx, c)
	}
	if !res.Approved {
		c.Status, c.Reason = store.StatusRejected, inst.Config.Name+" rejected: "+strings.Join(res.Rejections, "; ")
		e.act.Printf(activity.Info, "%s: %s", describe(c), c.Reason)
		return false, e.store.Save(ctx, c)
	}
	now := e.now()
	c.Status, c.Reason, c.DecidedAt = store.StatusPushed, "pushed to "+inst.Config.Name, &now
	if err := e.store.Save(ctx, c); err != nil {
		return true, err
	}
	if err := e.supersede(ctx, c); err != nil {
		return true, err
	}
	if !missing {
		if err := e.store.RecordUpgrade(ctx, inst.Config.Name, upgrades, repacks, c.ID); err != nil {
			return true, err
		}
	}
	e.log.Info("release pushed", "instance", inst.Config.Name, "title", c.Title)
	if missing {
		e.act.Printf(activity.Info, "%s pushed to %s (missing item, passthrough)", describe(c), inst.Config.Name)
	} else {
		e.act.Printf(activity.Upgraded, "%s pushed to %s%s", describe(c), inst.Config.Name, manualTag(c))
	}
	return true, nil
}

// dryRunMark records what would happen to a due group now that every gate has
// passed, without doing it: which releases processGroup would grab, which
// would be superseded and which would wait for another to finish. claimed are
// the items of the group's releases in flight. The releases stay held.
func (e *Engine) dryRunMark(ctx context.Context, inst *Instance, held []store.Candidate, missing bool, claimed map[int]bool) error {
	action := "would download"
	switch {
	case missing || !inst.importMode():
		action = "would push to " + inst.Config.Name
	default:
		if c := e.clientFor(inst, held[0].Protocol); c != nil {
			action += " via " + c.Name()
		} else {
			action = "would fail: no download client configured for " + held[0].Protocol
		}
	}
	covered := map[int64]bool{}
	for i := range held {
		c := &held[i]
		reason := "dry run: " + action
		switch {
		case covered[c.ID]:
			reason = "dry run: a better release would be chosen"
		case overlaps(claimed, c.ItemIDs):
			reason = "dry run: would wait for another release for this item"
		default:
			if wait := e.pushPlaybackWait(ctx, inst, c, missing); wait != "" {
				reason = wait
				break
			}
			for id := range itemsOf([]store.Candidate{*c}) {
				claimed[id] = true
			}
			for _, o := range held[i+1:] {
				if covers(c.ItemIDs, o.ItemIDs) {
					covered[o.ID] = true
				}
			}
			if c.Reason != reason { // once per change, not every tick
				e.act.Printf(activity.Info, "%s %s", describe(c), reason)
			}
		}
		if err := e.setReason(ctx, c, reason); err != nil {
			return err
		}
	}
	return nil
}

func manualTag(c *store.Candidate) string {
	if c.Manual {
		return " (manual)"
	}
	return ""
}
