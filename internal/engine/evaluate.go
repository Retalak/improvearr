package engine

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/Retalak/improvearr/internal/arr"
)

// EvalOptions tune EvaluateUpgrade.
type EvalOptions struct {
	// MinFormatScoreGain is improvearr's extra custom format score gain, required
	// on top of the profile's minUpgradeFormatScore.
	MinFormatScoreGain int
	// IgnoreUpgradeAllowed evaluates the profile as if upgrades were allowed. Used in
	// import mode, where "Upgrades Allowed" is turned off so the *arr never upgrades by itself.
	IgnoreUpgradeAllowed bool
	// IgnoreRevisions judges releases as if propers/repacks didn't exist, like the
	// *arr does when it won't take them: only the custom format score can make a
	// newer revision an upgrade. See ignoreRevisions.
	IgnoreRevisions bool
	// RefuseRepacks rejects a newer revision of an existing file's exact quality
	// outright, as the *arr refuses to grab one. See revisionRules.
	RefuseRepacks bool
}

// revisionRules turns the *arr's "Propers and Repacks" setting (arr.Propers*)
// into EvalOptions.IgnoreRevisions and EvalOptions.RefuseRepacks.
//
// "Do not prefer" makes the *arr ignore revisions everywhere. "Do not upgrade
// automatically" makes it refuse to grab a proper/repack of a file's quality,
// /release/push included, but its import still takes them. So in import mode,
// where improvearr downloads and only asks the *arr to import, they still count.
func revisionRules(setting string, importMode bool) (ignore, refuse bool) {
	switch setting {
	case arr.PropersDoNotPrefer:
		return true, false
	case arr.PropersDoNotUpgrade:
		return !importMode, !importMode
	}
	return false, false
}

// compareRevision orders revisions like the *arrs: by Real, then Version.
func compareRevision(a, b arr.Revision) int {
	if a.Real != b.Real {
		return cmp.Compare(a.Real, b.Real)
	}
	return cmp.Compare(a.Version, b.Version)
}

// RepacksNotPreferred starts the status of a release that would have been a
// proper/repack upgrade if the *arr preferred them.
const RepacksNotPreferred = "repacks not preferred"

// noteRepacks puts RepacksNotPreferred in front of reason when notPreferred is set.
func noteRepacks(notPreferred bool, reason string) string {
	if notPreferred {
		return RepacksNotPreferred + "; " + reason
	}
	return reason
}

// Verdict is the outcome of comparing a release against an existing file.
type Verdict struct {
	Upgrade bool
	Reason  string
	// Repack is true when the upgrade is a proper/repack of the existing file's
	// exact quality: the *arrs let those through the cutoff and "Upgrades Allowed".
	Repack bool
	// RepackNotPreferred is true when the release is a newer revision of the
	// existing file's quality, but the *arr doesn't prefer propers/repacks.
	RepackNotPreferred bool
}

// EvaluateUpgrade mirrors the Sonarr/Radarr upgrade rules (quality ranking,
// cutoff, revisions, custom format scores) and adds improvearr's extra
// minFormatScoreGain on top of the profile's minUpgradeFormatScore. It is a
// pure function so it can be unit tested.
func EvaluateUpgrade(p *arr.QualityProfile, current *arr.MediaFile, rel *arr.ParsedRelease, opts EvalOptions) Verdict {
	no := func(f string, a ...any) Verdict { return Verdict{Reason: fmt.Sprintf(f, a...)} }

	revCmp := compareRevision(rel.Quality.Revision, current.Quality.Revision)
	exactNewer := revCmp > 0 && rel.Quality.Quality.ID == current.Quality.Quality.ID
	if exactNewer && opts.RefuseRepacks && !current.Queued {
		return Verdict{RepackNotPreferred: true, Reason: "proper/repack downloading is disabled"}
	}
	// A newer revision of the exact same quality: the *arrs take it even when
	// upgrades are off or the cutoff is met (unless they ignore revisions).
	repack := !opts.IgnoreRevisions && exactNewer
	if repack && rel.Quality.Revision.IsRepack && !current.Queued {
		// A REPACK fixes its own group's release: the *arrs only take one from
		// the existing file's group. (A PROPER is by another group by definition.)
		switch {
		case current.ReleaseGroup == "":
			return no("repack, but the release group of the existing file is unknown")
		case rel.ReleaseGroup == "":
			return no("repack, but the release group of this release is unknown")
		case !strings.EqualFold(rel.ReleaseGroup, current.ReleaseGroup):
			return no("repack from a different release group (%s; existing file is %s)", rel.ReleaseGroup, current.ReleaseGroup)
		}
	}

	if !p.UpgradeAllowed && !opts.IgnoreUpgradeAllowed && !repack {
		return no("profile %q does not allow upgrades", p.Name)
	}
	newRank := p.RankOf(rel.Quality.Quality.ID)
	if !newRank.Known || !newRank.Allowed {
		return no("quality %s is not wanted by profile %q", rel.Quality.Quality.Name, p.Name)
	}
	if rel.CustomFormatScore < p.MinFormatScore {
		return no("custom format score %d is below the profile minimum %d", rel.CustomFormatScore, p.MinFormatScore)
	}

	notPreferred := false
	curRank := p.RankOf(current.Quality.Quality.ID)
	cutoff := p.CutoffIndex()
	qualityCutoffMet := curRank.Known && curRank.Index >= cutoff
	if qualityCutoffMet && current.CustomFormatScore >= p.CutoffFormatScore && !repack {
		return no("existing file already meets the cutoff (%s, score %d)",
			current.Quality.Quality.Name, current.CustomFormatScore)
	}

	switch {
	case newRank.Index < curRank.Index:
		return no("quality %s is worse than existing %s", rel.Quality.Quality.Name, current.Quality.Quality.Name)

	case newRank.Index > curRank.Index:
		if qualityCutoffMet {
			// Quality cutoff is met; only custom format score can still improve.
			break
		}
		if rel.CustomFormatScore < current.CustomFormatScore {
			// The *arrs accept better quality regardless of score; we do too, but
			// say so to make the decision visible in the UI.
			return Verdict{Upgrade: true, Reason: fmt.Sprintf("better quality %s > %s (score drops %d → %d)",
				rel.Quality.Quality.Name, current.Quality.Quality.Name, current.CustomFormatScore, rel.CustomFormatScore)}
		}
		return Verdict{Upgrade: true, Reason: fmt.Sprintf("better quality %s > %s",
			rel.Quality.Quality.Name, current.Quality.Quality.Name)}

	default: // same rank
		if opts.IgnoreRevisions {
			// The *arr ignores revisions: fall through to the score check.
			notPreferred = revCmp > 0
			break
		}
		if repack {
			return Verdict{Upgrade: true, Repack: true, Reason: "proper/repack of the same quality"}
		}
		if revCmp > 0 {
			// A newer revision of another quality in the same group: an ordinary upgrade.
			return Verdict{Upgrade: true, Reason: fmt.Sprintf("newer revision of an equal quality (%s → %s)",
				current.Quality.Quality.Name, rel.Quality.Quality.Name)}
		}
		if revCmp < 0 {
			return no("older revision than the existing file")
		}
	}

	minGain := max(p.MinUpgradeFormatScore, 1) + max(opts.MinFormatScoreGain, 0)
	gain := rel.CustomFormatScore - current.CustomFormatScore
	if gain >= minGain {
		return Verdict{Upgrade: true, RepackNotPreferred: notPreferred, Reason: fmt.Sprintf("custom format score %d → %d (+%d)",
			current.CustomFormatScore, rel.CustomFormatScore, gain)}
	}
	v := no("custom format score gain %+d is below the required %d", gain, minGain)
	v.RepackNotPreferred = notPreferred
	return v
}
