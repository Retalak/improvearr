package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Retalak/improvearr/internal/activity"
	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/download"
	"github.com/Retalak/improvearr/internal/store"
)

// How long a finished download may show no importable files (e.g. path mapping
// not visible yet) before it is failed.
const noFilesGrace = 30 * time.Minute

// importPlan is what improvearr asked the *arr to import, kept to verify the result.
type importPlan struct {
	Files    []arr.ImportFile `json:"files"`
	Previous map[int]int      `json:"previous"`          // item ID -> file ID before the import (0 = none)
	Upgrades []int            `json:"upgrades"`          // item IDs that had a file (count toward max_upgrades)
	Repacks  []int            `json:"repacks,omitempty"` // those of Upgrades the import is a proper/repack for
	Skipped  []string         `json:"skipped,omitempty"`
}

// advance moves an in-flight candidate along: downloading -> downloaded ->
// importing -> imported. force skips the schedule and playback gates.
func (e *Engine) advance(ctx context.Context, c *store.Candidate, force bool) error {
	inst, ok := e.Instance(c.Instance)
	if !ok {
		e.decide(c, store.StatusFailed, "instance no longer configured")
		return e.store.Save(ctx, c)
	}
	switch c.Status {
	case store.StatusDownloading:
		if err := e.checkDownload(ctx, inst, c); err != nil || c.Status != store.StatusDownloaded {
			return err
		}
		fallthrough
	case store.StatusDownloaded:
		if err := e.startImport(ctx, inst, c, force); err != nil || c.Status != store.StatusImporting {
			return err
		}
		fallthrough
	case store.StatusImporting:
		return e.checkImport(ctx, inst, c)
	}
	return nil
}

func (e *Engine) checkDownload(ctx context.Context, inst *Instance, c *store.Candidate) error {
	client := e.c().clients[c.DownloadClient]
	if client == nil {
		e.decide(c, store.StatusFailed, "download client "+c.DownloadClient+" no longer configured")
		c.DownloadFailed = true
		return e.store.Save(ctx, c)
	}
	item, err := client.Status(ctx, c.DownloadID)
	if err != nil {
		c.Reason = "download client error: " + err.Error()
		e.act.Errorf("%s: checking download: %v", client.Name(), err)
		return e.store.Save(ctx, c)
	}
	switch {
	case item == nil:
		return e.failDownload(ctx, inst, c, "removed from "+client.Name(), false)
	case item.State == download.StateFailed && client.Protocol() != "torrent":
		return e.failDownload(ctx, inst, c, "download failed: "+item.Message, true)
	case item.State == download.StateCompleted:
		c.Status, c.Progress, c.StageAt = store.StatusDownloaded, 1, e.now()
		c.DownloadPath = client.MapPath(item.ContentPath, inst.Config.Name)
		c.Reason = "downloaded; waiting to import"
		e.act.Printf(activity.Active, "%s download finished", describe(c))
		return e.store.Save(ctx, c)
	}
	prev := c.Reason
	c.Progress = item.Progress
	c.Reason = fmt.Sprintf("downloading via %s (%.0f%%)", client.Name(), item.Progress*100)
	switch {
	case item.State == download.StateFailed:
		// A torrent in an error state (disk full, missing files, ...) is left in
		// the client and waited on: it may recover, and download_timeout with
		// torrent_timeout_action decides whether it is ever removed.
		c.Reason = fmt.Sprintf("waiting: %s; fix it in %s", item.Message, client.Name())
		if c.Reason != prev { // once per change, not every tick
			e.act.Errorf("%s: %s", describe(c), item.Message)
		}
	case item.Message != "" && item.Progress >= 1:
		c.Reason = fmt.Sprintf("post-processing in %s: %s", client.Name(), item.Message)
	}
	if t := inst.Config.Rules.DownloadTimeout.D(); t > 0 && e.now().Sub(c.StageAt) > t {
		if keepTimedOut(inst.Config.Rules.TorrentTimeoutAction, client.Protocol(), item.Progress) {
			c.Reason += fmt.Sprintf("; past download_timeout (%s), kept by torrent_timeout_action", t)
			return e.store.Save(ctx, c)
		}
		return e.failDownload(ctx, inst, c, fmt.Sprintf("download did not finish within %s", t), true)
	}
	return e.store.Save(ctx, c)
}

// keepTimedOut reports whether a download past download_timeout should be left
// alone instead of failed, per torrent_timeout_action. Usenet is always failed.
func keepTimedOut(action, protocol string, progress float64) bool {
	if protocol != "torrent" {
		return false
	}
	switch action {
	case config.TimeoutNone:
		return true
	case config.TimeoutDeleteIfEmpty, "": // "" = the default, delete_if_empty
		return progress > 0
	}
	return false
}

// startImport applies the import gates, checks the files with the *arr's
// manual-import preview and improvearr's own rules, then starts the import.
func (e *Engine) startImport(ctx context.Context, inst *Instance, c *store.Candidate, force bool) error {
	rules := inst.Config.Rules
	wait := func(reason string) error {
		if !strings.HasPrefix(reason, "dry run:") {
			reason = "waiting: " + reason
		}
		c.Reason = reason
		return e.store.Save(ctx, c)
	}
	// waitErr is wait for a failed call to another app, which is also logged as an error.
	waitErr := func(what string, err error) error {
		e.act.Errorf("%s: %s: %v", describe(c), what, err)
		return wait(what + ": " + err.Error())
	}
	if !force {
		if rules.Schedule.GatesImport() && !rules.Schedule.Allows(e.now()) {
			return wait("outside the allowed import schedule")
		}
		if rules.Playback.Enabled && e.Tracearr() != nil {
			watching, who, err := e.isPlaying(ctx, inst, c)
			if err != nil {
				return waitErr("tracearr unavailable", err)
			}
			if watching {
				return wait("currently being watched by " + who)
			}
		}
	}

	ac := inst.Client
	preview, err := ac.ManualImportPreview(ctx, c.DownloadPath)
	if err != nil {
		return waitErr(inst.Config.Name+" could not read the download", err)
	}
	if len(preview) == 0 {
		if e.now().Sub(c.StageAt) > noFilesGrace { // fail logs it
			return e.fail(ctx, inst, c, fmt.Sprintf("%s found no importable files at %s (check path_mappings)",
				inst.Config.Name, c.DownloadPath), false)
		}
		return wait(fmt.Sprintf("%s sees no files at %s yet", inst.Config.Name, c.DownloadPath))
	}

	parsed, err := ac.Parse(ctx, c.Title)
	if err != nil {
		return waitErr("parsing release", err)
	}
	if parsed.Media == nil {
		return e.fail(ctx, inst, c, "release no longer matches anything in "+inst.Config.Name, false)
	}
	profile, err := ac.QualityProfile(ctx, parsed.Media.QualityProfileID)
	if err != nil {
		return waitErr("loading quality profile", err)
	}
	excluded := profileExcluded(inst, parsed.Media.QualityProfileID, profile)
	opts, err := e.evalOptions(ctx, inst)
	if err != nil {
		return waitErr("loading media management settings", err)
	}
	var ids []int
	for _, it := range preview {
		ids = append(ids, it.ItemIDs()...)
	}
	current, err := ac.CurrentFiles(ctx, ids)
	if err != nil {
		return waitErr("loading current files", err)
	}

	// When several importable files cover the same episode (usually the full
	// file plus a sample the *arr did not flag), only the largest is imported.
	largest := map[int]int{} // episode/movie ID -> index into preview
	for i, it := range preview {
		if it.MediaID() != parsed.Media.ID || len(it.Rejections) > 0 {
			continue
		}
		for _, id := range it.ItemIDs() {
			if j, ok := largest[id]; !ok || it.Size > preview[j].Size {
				largest[id] = i
			}
		}
	}

	plan := importPlan{Previous: map[int]int{}}
	// The episodes this release won among the releases held with it; files for
	// other episodes are left to the releases that won them.
	owned := c.Owned()
	files := map[int]*arr.MediaFile{}
	for i, it := range preview {
		name := it.Name
		if name == "" {
			name = it.Path
		}
		if it.MediaID() != parsed.Media.ID {
			plan.Skipped = append(plan.Skipped, name+": matched a different "+mediaNoun(ac.Kind))
			continue
		}
		if len(it.Rejections) > 0 {
			for _, r := range it.Rejections {
				if r.Temporary() {
					return wait(inst.Config.Name + ": " + r.Reason)
				}
			}
			plan.Skipped = append(plan.Skipped, name+": "+it.Rejections[0].Reason)
			continue
		}
		itemIDs := it.ItemIDs()
		if len(itemIDs) == 0 {
			plan.Skipped = append(plan.Skipped, name+": no episodes matched")
			continue
		}
		if j, dup := duplicateOf(largest, i, itemIDs); dup {
			other := preview[j].Name
			if other == "" {
				other = preview[j].Path
			}
			plan.Skipped = append(plan.Skipped, name+": smaller duplicate of "+other+" (likely a sample)")
			continue
		}
		if !covers(owned, itemIDs) {
			plan.Skipped = append(plan.Skipped, name+": left to a better release for that episode")
			continue
		}
		rel := &arr.ParsedRelease{Quality: it.QualityModel(), CustomFormatScore: it.CustomFormatScore, ReleaseGroup: it.ReleaseGroup}
		ok, repacks := true, map[int]bool{}
		for _, id := range itemIDs {
			fid := current[id]
			if fid == 0 {
				continue // nothing to replace; importing fills a gap
			}
			if excluded != "" {
				plan.Skipped, ok = append(plan.Skipped, name+": "+excluded), false
				break
			}
			f, seen := files[fid]
			if !seen {
				if f, err = ac.FileByID(ctx, fid); err != nil {
					return waitErr("loading current file", err)
				}
				files[fid] = f
			}
			v := EvaluateUpgrade(profile, f, rel, opts)
			if !v.Upgrade {
				plan.Skipped, ok = append(plan.Skipped, name+": "+noteRepacks(v.RepackNotPreferred, v.Reason)), false
				break
			}
			// A pack grabbed for its other episodes may also upgrade those at the
			// limit (packs_bypass_max_upgrades).
			if !(parsed.Pack && inst.Config.Rules.PacksBypassMaxUpgrades) {
				if reason, err := e.limitReached(ctx, inst, id, v); err != nil {
					return err
				} else if reason != "" {
					plan.Skipped, ok = append(plan.Skipped, name+": "+reason), false
					break
				}
			}
			if v.Repack {
				repacks[id] = true
			}
		}
		if !ok {
			continue
		}
		plan.Files = append(plan.Files, ac.FileFromPreview(it, c.Title))
		for _, id := range itemIDs {
			plan.Previous[id] = current[id]
			if current[id] != 0 {
				plan.Upgrades = append(plan.Upgrades, id)
				if repacks[id] {
					plan.Repacks = append(plan.Repacks, id)
				}
			}
		}
	}

	if inst.Config.DryRun && !force {
		reason := fmt.Sprintf("dry run: would import %d file(s) into %s (use Import now to import it)",
			len(plan.Files), inst.Config.Name)
		if len(plan.Files) == 0 {
			reason = "dry run: would reject: nothing to import: " + strings.Join(plan.Skipped, "; ")
		}
		if c.Reason != reason { // once per change, not every tick
			e.act.Printf(activity.Info, "%s %s", describe(c), reason)
		}
		return wait(reason)
	}
	if len(plan.Files) == 0 {
		// Torrents stay in the client to keep seeding (removing them can earn
		// hit-and-run warnings); only usenet leftovers are cleaned up.
		if c.Protocol == "usenet" {
			e.removeDownload(ctx, c, true)
		}
		e.decide(c, store.StatusRejected, "nothing to import: "+strings.Join(plan.Skipped, "; "))
		e.act.Printf(activity.Info, "%s not imported: %s", describe(c), c.Reason)
		return e.store.Save(ctx, c)
	}

	cmdID, err := ac.ManualImport(ctx, plan.Files, e.importMode(inst, c))
	if err != nil {
		return waitErr("starting import", err)
	}
	raw, _ := json.Marshal(plan)
	c.Status, c.CommandID, c.ImportPlan, c.StageAt = store.StatusImporting, cmdID, string(raw), e.now()
	c.Reason = fmt.Sprintf("importing %d file(s) into %s", len(plan.Files), inst.Config.Name)
	if len(plan.Skipped) > 0 {
		c.Reason += fmt.Sprintf(" (skipped %d)", len(plan.Skipped))
	}
	e.log.Info("import started", "instance", inst.Config.Name, "title", c.Title, "files", len(plan.Files))
	e.act.Printf(activity.Active, "%s %s%s", describe(c), c.Reason, manualTag(c))
	return e.store.Save(ctx, c)
}

func (e *Engine) importMode(inst *Instance, c *store.Candidate) string {
	if m := inst.Config.ImportMode; m != "auto" {
		return m
	}
	if c.Protocol == "usenet" {
		return "move"
	}
	return "copy" // the *arr hardlinks when "Use Hardlinks instead of Copy" is on; torrents keep seeding
}

// checkImport waits for the ManualImport command and verifies the files were replaced.
func (e *Engine) checkImport(ctx context.Context, inst *Instance, c *store.Candidate) error {
	status, msg, err := inst.Client.CommandStatus(ctx, c.CommandID)
	if err != nil {
		c.Reason = "checking import: " + err.Error()
		e.act.Errorf("%s: checking import: %v", inst.Config.Name, err)
		return e.store.Save(ctx, c)
	}
	switch status {
	case "queued", "started":
		return nil
	case "completed":
	default:
		return e.fail(ctx, inst, c, fmt.Sprintf("import %s in %s: %s", status, inst.Config.Name, msg), false)
	}

	var plan importPlan
	if err := json.Unmarshal([]byte(c.ImportPlan), &plan); err != nil {
		return e.fail(ctx, inst, c, "corrupt import plan: "+err.Error(), false)
	}
	ids := make([]int, 0, len(plan.Previous))
	for id := range plan.Previous {
		ids = append(ids, id)
	}
	after, err := inst.Client.CurrentFiles(ctx, ids)
	if err != nil {
		c.Reason = "verifying import: " + err.Error()
		e.act.Errorf("%s: verifying import: %v", inst.Config.Name, err)
		return e.store.Save(ctx, c)
	}
	imported := map[int]bool{}
	for _, id := range ids {
		if after[id] != 0 && after[id] != plan.Previous[id] {
			imported[id] = true
		}
	}
	if len(imported) == 0 {
		return e.fail(ctx, inst, c, "import finished but no files were replaced; check the "+inst.Config.Name+" logs", false)
	}
	var counted []int
	for _, id := range plan.Upgrades {
		if imported[id] {
			counted = append(counted, id)
		}
	}
	if err := e.store.RecordUpgrade(ctx, inst.Config.Name, counted, plan.Repacks, c.ID); err != nil {
		return err
	}
	c.Status = store.StatusImported
	c.Reason = fmt.Sprintf("imported into %s (%d of %d items replaced)", inst.Config.Name, len(imported), len(ids))
	e.cleanupAfterImport(ctx, inst, c)
	e.log.Info("import finished", "instance", inst.Config.Name, "title", c.Title, "items", len(imported))
	e.act.Printf(activity.Upgraded, "%s %s (was %s)", describe(c), c.Reason, orDash(c.CurrentLabel))
	return e.store.Save(ctx, c)
}

func (e *Engine) cleanupAfterImport(ctx context.Context, inst *Instance, c *store.Candidate) {
	mode := e.importMode(inst, c)
	switch {
	case c.Protocol == "usenet":
		e.removeDownload(ctx, c, true) // job folder is leftovers once imported
	case mode == "move":
		e.removeDownload(ctx, c, false) // the *arr moved the data away; drop the torrent
	case inst.Config.Rules.RemoveAfterImport:
		e.removeDownload(ctx, c, true) // hardlink/copy remains in the library
	}
}

// fail marks a candidate failed, optionally blocklisting the release and removing its data.
func (e *Engine) fail(ctx context.Context, inst *Instance, c *store.Candidate, reason string, block bool) error {
	if block {
		if err := e.store.Block(ctx, inst.Config.Name, c.Title, reason); err != nil {
			return err
		}
		e.removeDownload(ctx, c, true)
	}
	e.decide(c, store.StatusFailed, reason)
	e.log.Warn("release failed", "instance", inst.Config.Name, "title", c.Title, "reason", reason)
	e.act.Errorf("%s failed: %s", describe(c), reason)
	return e.store.Save(ctx, c)
}

// failDownload is fail for a release that failed because of its download
// client, which is what fallback_delay waits on.
func (e *Engine) failDownload(ctx context.Context, inst *Instance, c *store.Candidate, reason string, block bool) error {
	c.DownloadFailed = true
	return e.fail(ctx, inst, c, reason, block)
}

// decide gives a candidate a final status, stamped with the engine's clock:
// the fallback_delay of releases waiting on it runs from then.
func (e *Engine) decide(c *store.Candidate, st store.Status, reason string) {
	now := e.now()
	c.Status, c.Reason, c.DecidedAt = st, reason, &now
}

func (e *Engine) removeDownload(ctx context.Context, c *store.Candidate, deleteData bool) {
	client := e.c().clients[c.DownloadClient]
	if client == nil || c.DownloadID == "" {
		return
	}
	if inst, ok := e.Instance(c.Instance); ok && inst.Config.DryRun && !c.Manual {
		e.log.Info("dry run: would remove download", "client", client.Name(), "title", c.Title, "delete_data", deleteData)
		return
	}
	if err := client.Remove(ctx, c.DownloadID, deleteData); err != nil {
		e.log.Warn("removing download", "client", client.Name(), "title", c.Title, "err", err)
		e.act.Errorf("%s: removing download from %s: %v", describe(c), client.Name(), err)
	}
}

// duplicateOf reports whether a larger preview file than file i covers any of
// its items, and which one.
func duplicateOf(largest map[int]int, i int, itemIDs []int) (int, bool) {
	for _, id := range itemIDs {
		if j, ok := largest[id]; ok && j != i {
			return j, true
		}
	}
	return 0, false
}

func mediaNoun(k arr.Kind) string {
	if k == arr.Radarr {
		return "movie"
	}
	return "series"
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
