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
	"github.com/Retalak/improvearr/internal/store"
)

// In import mode a due group's releases are chosen episode by episode. Every
// episode goes to the best release that upgrades it (best = the order of
// store.Held: quality, custom format score, revision, then the release
// covering more episodes, so a season pack wins a tie). Each release that wins
// enough episodes is downloaded, and its import is limited to the episodes it
// won (store.Candidate.OwnedIDs), so releases owning different episodes
// download side by side and never import the same episode twice.

// outcome is what happens to a due release when its group is chosen.
type outcome int

const (
	beaten  outcome = iota // better releases won its episodes: waits for them, in case they fail
	picked                 // downloaded, importing its owned episodes
	waiting                // its episodes are in flight in another release: stays held
)

type choice struct {
	outcome outcome
	owned   []int // picked: the episodes it is to import
	winner  int64 // beaten: a release that won one of its episodes
}

// choose shares the episodes of a group's due releases out between them.
// held are the releases best first, evs their fresh evaluations, and busy the
// episodes releases of the group in flight are importing.
//
// The releases are taken best first. Each one owns the episodes it upgrades
// that are neither in flight nor owned by a better release, plus any episodes
// without a file that no better release fills. A season pack is picked when it
// still owns at least its pack_min_upgrade_percent share (ev.need) of the
// episodes it upgrades; a release that is one file for its episodes only when
// it owns all of them. A release that isn't picked waits if some of its
// episodes are in flight, since it may be the best for them once they land;
// otherwise it is beaten.
func choose(held []store.Candidate, evs map[int64]*evaluation, busy map[int]bool) map[int64]choice {
	owner := map[int]int64{}
	out := map[int64]choice{}
	for _, c := range held {
		ev := evs[c.ID]
		var owned []int
		blocked, lost := false, int64(0)
		for _, id := range ev.upgrades {
			switch {
			case busy[id]:
				blocked = true
			case owner[id] != 0:
				if lost == 0 {
					lost = owner[id]
				}
			default:
				owned = append(owned, id)
			}
		}
		upgraded := len(owned)
		// Episodes it fills or (packs_bypass_max_upgrades) upgrades past the
		// limit come along, but don't count toward its share.
		for _, id := range slices.Concat(ev.noFile, ev.capped) {
			switch {
			case busy[id]:
				blocked = true
			case owner[id] != 0:
				if !ev.pack && lost == 0 {
					lost = owner[id] // its file would replace what the other release imports
				}
			default:
				owned = append(owned, id)
			}
		}
		ok := upgraded > 0 && upgraded >= ev.need
		if !ev.pack && (blocked || lost != 0) {
			ok = false // one file for all its episodes: imported whole or not at all
		}
		switch {
		case ok:
			for _, id := range owned {
				owner[id] = c.ID
			}
			out[c.ID] = choice{outcome: picked, owned: owned}
		case blocked:
			out[c.ID] = choice{outcome: waiting}
		default:
			out[c.ID] = choice{outcome: beaten, winner: lost}
		}
	}
	return out
}

// grabPerItem re-checks a due group's releases in import mode, chooses between
// them episode by episode (see choose), and starts the downloads. inflight are
// the group's releases downloading or importing.
//
// A beaten release is not dropped: it stays held, waiting for the releases
// that beat it. If they fail (to start, to download or to import) it is
// chosen again; once one is imported it is re-checked against the result,
// and superseded if it is no longer an upgrade.
func (e *Engine) grabPerItem(ctx context.Context, inst *Instance, held []store.Candidate, inflight []store.Candidate) error {
	dry := inst.Config.DryRun
	busy := map[int]string{} // episode -> the in-flight release importing it
	for _, c := range inflight {
		for _, id := range c.Owned() {
			busy[id] = c.Title
		}
	}
	busySet := map[int]bool{}
	for id := range busy {
		busySet[id] = true
	}
	// waitReason says what a held release waiting on in-flight episodes waits for.
	waitReason := func(c *store.Candidate) string {
		title := ""
		for _, id := range c.ItemIDs {
			if t, ok := busy[id]; ok {
				title = t
				break
			}
		}
		what := "some of its episodes"
		if inst.Client.Kind == arr.Radarr {
			what = "this movie"
		}
		if dry {
			return "dry run: would wait for " + title + ", in flight with " + what
		}
		return "waiting: " + title + " is in flight with " + what
	}

	now := e.now()
	// wait leaves a held release waiting on another release of its group, with
	// this reason. max_hold doesn't count the time it waits.
	wait := func(c *store.Candidate, reason string) error {
		if !dry {
			if err := e.store.StartInflightWait(ctx, c.ID, now); err != nil {
				return err
			}
		}
		return e.setReason(ctx, c, reason)
	}

	evs := map[int64]*evaluation{}
	var live []store.Candidate
	for i := range held {
		c := &held[i]
		if !slices.ContainsFunc(c.ItemIDs, func(id int) bool { return !busySet[id] }) {
			// Every episode is in flight in another release: nothing to choose
			// yet, so don't spend calls to the *arr re-checking it.
			if err := wait(c, waitReason(c)); err != nil {
				return err
			}
			continue
		}
		if !c.InflightWait.IsZero() {
			// A fallback whose release it waited on failed because of its
			// download client takes over only fallback_delay after that. Other
			// endings (a failed or rejected import, a manual reject) hand over at once.
			at, title, ok, err := e.store.LastDownloadFailure(ctx, c.GroupKey, c.ItemIDs, c.InflightWait)
			if err != nil {
				return err
			}
			if until := at.Add(inst.Config.Rules.FallbackDelay.D()); ok && now.Before(until) {
				reason := fmt.Sprintf("waiting: %s failed; this release can take over at %s",
					title, until.In(time.Local).Format("2006-01-02 15:04"))
				if err := wait(c, reason); err != nil {
					return err
				}
				continue
			}
		}
		if dry {
			// Nothing changes in dry run: a release that is no longer an upgrade
			// stays held, and is only marked.
			ev, err := e.evaluate(ctx, inst, c.Title)
			switch {
			case err != nil:
				if err := e.setReason(ctx, c, "dry run: re-check failed: "+err.Error()); err != nil {
					return err
				}
			case !ev.ok:
				if err := e.setReason(ctx, c, ev.status("dry run: would drop: no longer an upgrade: ")); err != nil {
					return err
				}
			default:
				evs[c.ID] = ev
				live = append(live, *c)
			}
			continue
		}
		// A release of the group imported since this one arrived, for some of
		// the same episodes, is what this one waited for: if it is no longer an
		// upgrade, that release superseded it.
		by, err := e.store.ImportedOverlapping(ctx, c.GroupKey, c.ItemIDs, c.FirstSeen)
		if err != nil {
			return err
		}
		ev, err := e.recheck(ctx, inst, c, by)
		if errors.Is(err, errQueueWait) {
			return nil
		}
		if err != nil {
			return err
		}
		if ev != nil {
			evs[c.ID] = ev
			live = append(live, *c)
		}
	}

	choices := choose(live, evs, busySet)
	byID := map[int64]*store.Candidate{}
	for i := range live {
		byID[live[i].ID] = &live[i]
	}
	action := "dry run: would download"
	if client := e.clientFor(inst, held[0].Protocol); client != nil {
		action += " via " + client.Name()
	}
	for i := range live {
		c := &live[i]
		ch := choices[c.ID]
		switch ch.outcome {
		case waiting:
			if err := wait(c, waitReason(c)); err != nil {
				return err
			}
		case beaten:
			winner := "a better release"
			if w := byID[ch.winner]; w != nil {
				winner = w.Title
			}
			reason := "waiting: a better release was chosen (" + winner + "); kept in case it fails"
			if dry {
				reason = "dry run: a better release would be chosen (" + winner + "); this one would wait in case it fails"
			}
			if err := wait(c, reason); err != nil {
				return err
			}
		case picked:
			c.OwnedIDs, c.OwnedLabel = ch.owned, ""
			if len(ch.owned) < len(c.ItemIDs) {
				c.OwnedLabel = episodesLabel(evs[c.ID].parsed.Items, ch.owned)
			}
			if dry {
				reason := action + ownedNote(c)
				if c.Reason != reason { // once per change, not every tick
					e.act.Printf(activity.Info, "%s %s", describe(c), reason)
				}
				c.OwnedIDs, c.OwnedLabel = nil, "" // not saved: nothing was grabbed
				if err := e.setReason(ctx, c, reason); err != nil {
					return err
				}
				continue
			}
			if err := e.store.EndInflightWait(ctx, c, now); err != nil {
				return err
			}
			if _, err := e.begin(ctx, inst, c, false, evs[c.ID]); err != nil {
				return fmt.Errorf("%s: %w", c.Title, err)
			}
		}
	}
	return nil
}

// episodesLabel names the episodes among items with these IDs, joining runs
// in a season: "S02E01–E02, S02E04".
func episodesLabel(items []arr.MediaItem, ids []int) string {
	var eps []arr.MediaItem
	for _, it := range items {
		if slices.Contains(ids, it.ID) {
			eps = append(eps, it)
		}
	}
	slices.SortFunc(eps, func(a, b arr.MediaItem) int {
		if a.Season != b.Season {
			return a.Season - b.Season
		}
		return a.Episode - b.Episode
	})
	var parts []string
	for i := 0; i < len(eps); {
		j := i
		for j+1 < len(eps) && eps[j+1].Season == eps[i].Season && eps[j+1].Episode == eps[j].Episode+1 {
			j++
		}
		part := fmt.Sprintf("S%02dE%02d", eps[i].Season, eps[i].Episode)
		if j > i {
			part += fmt.Sprintf("–E%02d", eps[j].Episode)
		}
		parts = append(parts, part)
		i = j + 1
	}
	return strings.Join(parts, ", ")
}
