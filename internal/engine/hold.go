package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/store"
)

// processGroup handles a group of held releases for the same item(s) whose delay has elapsed.
// Only the releases that are due take part: a proper/repack queued with
// repacks_skip_delay can be due while the rest of its group still waits.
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
	if busy, err := e.store.GroupBusy(ctx, group); err != nil {
		return err
	} else if busy {
		// Wait for the in-flight release to finish; these are re-evaluated against the result.
		return e.store.SetGroupReason(ctx, group, "waiting: another release for this item is in flight", now)
	}

	missing := strings.HasPrefix(group, "missing:")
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
				if now.After(c.HoldUntil.Add(rules.MaxHold.D())) {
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
		if !inst.importMode() && rules.Playback.Enabled && e.Tracearr() != nil {
			watching, who, err := e.isPlaying(ctx, inst, &held[0])
			if err != nil {
				e.act.Errorf("%s: tracearr unavailable: %v", describe(&held[0]), err)
				return e.store.SetGroupReason(ctx, group, "waiting: tracearr unavailable: "+err.Error(), now)
			}
			if watching {
				return e.store.SetGroupReason(ctx, group, "waiting: currently being watched by "+who, now)
			}
		}
	}

	if inst.Config.DryRun {
		return e.dryRunMark(ctx, inst, held, missing)
	}

	for i := range held {
		done, err := e.grab(ctx, inst, &held[i], missing)
		if errors.Is(err, errQueueWait) {
			return nil
		}
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	return nil
}

// grab re-validates one held candidate and starts it: a download in import
// mode, or a push in push mode (and always for missing passthrough). It returns
// true once the candidate is on its way, so the rest of its group is superseded.
func (e *Engine) grab(ctx context.Context, inst *Instance, c *store.Candidate, missing bool) (bool, error) {
	var upgrades, repacks []int
	if !missing {
		// Library state may have changed while we were holding.
		ev, err := e.evaluate(ctx, inst, c.Title)
		if err != nil {
			c.Status, c.Reason = store.StatusFailed, err.Error()
			e.act.Errorf("%s: re-checking before grab failed: %v", describe(c), err)
			return false, e.store.Save(ctx, c)
		}
		if ev.ok && len(ev.queued) > 0 && !c.Manual {
			// The *arr started (another) first download for the item meanwhile.
			return false, e.startQueueWait(ctx, inst, c, ev)
		}
		if !ev.ok {
			c.Status, c.Reason = store.StatusRejected, ev.status("no longer an upgrade: ")
			e.act.Printf(activity.Info, "%s dropped from the queue: %s", describe(c), c.Reason)
			return false, e.store.Save(ctx, c)
		}
		upgrades, repacks = ev.upgrades, ev.repacks
	}
	if missing || !inst.importMode() {
		return e.push(ctx, inst, c, missing, upgrades, repacks)
	}

	client := e.clientFor(inst, c.Protocol)
	if client == nil {
		c.Status, c.Reason = store.StatusFailed, "no download client configured for "+c.Protocol
		e.act.Errorf("%s: %s", describe(c), c.Reason)
		return false, e.store.Save(ctx, c)
	}
	id, err := client.Add(ctx, download.Release{Title: c.Title, DownloadURL: c.DownloadURL, MagnetURL: c.MagnetURL})
	if err != nil {
		c.Status, c.Reason = store.StatusFailed, "sending to "+client.Name()+": "+err.Error()
		e.act.Errorf("%s: %s", describe(c), c.Reason)
		return false, e.store.Save(ctx, c)
	}
	c.Status, c.Reason = store.StatusDownloading, "downloading via "+client.Name()
	c.DownloadClient, c.DownloadID, c.StageAt, c.Progress = client.Name(), id, e.now(), 0
	if err := e.store.Save(ctx, c); err != nil {
		return true, err
	}
	e.log.Info("download started", "instance", inst.Config.Name, "title", c.Title, "client", client.Name())
	e.act.Printf(activity.Active, "%s download started via %s%s", describe(c), client.Name(), manualTag(c))
	return true, e.supersede(ctx, c)
}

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
// download of an item that had no file. Once that download is gone from the
// queue (imported, failed or removed), the wait ends: max_hold resumes where
// it paused, and the releases are re-checked against whatever file there is.
func (e *Engine) queueWait(ctx context.Context, inst *Instance, group string, held []store.Candidate) (bool, error) {
	waiting, err := e.store.QueueWaiting(ctx, group)
	if err != nil || !waiting {
		return false, err
	}
	queue, err := inst.Client.Queued(ctx, held[0].ItemIDs...)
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
	if err := e.store.EndQueueWait(ctx, group, now); err != nil {
		return false, err
	}
	e.act.Printf(activity.Info, "%s: %s's download finished; re-checking %d queued release(s)",
		describe(&held[0]), inst.Config.Name, len(held))
	return false, nil
}

// supersede marks the rest of c's group superseded now that c is on its way.
// A forced release beats the whole group; otherwise releases still waiting out
// their delay stay held and are re-checked against the result later.
func (e *Engine) supersede(ctx context.Context, c *store.Candidate) error {
	if c.Manual {
		return e.store.SupersedeGroup(ctx, c.GroupKey, c.ID)
	}
	return e.store.SupersedeDue(ctx, c.GroupKey, c.ID, e.now())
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
	c.Status, c.Reason = store.StatusPushed, "pushed to "+inst.Config.Name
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
// passed, without doing it. The releases stay held.
func (e *Engine) dryRunMark(ctx context.Context, inst *Instance, held []store.Candidate, missing bool) error {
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
	for i := range held {
		reason := "dry run: a better release would be chosen"
		if i == 0 {
			reason = "dry run: " + action
		}
		if held[i].Reason == reason {
			continue
		}
		if i == 0 { // once per change, not every tick
			e.act.Printf(activity.Info, "%s %s", describe(&held[i]), reason)
		}
		held[i].Reason = reason
		if err := e.store.Save(ctx, &held[i]); err != nil {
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
