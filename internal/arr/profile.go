package arr

import "strings"

// Rank describes where a quality sits in a profile. Qualities inside the same
// group share a rank, matching how Sonarr/Radarr treat grouped qualities as equal.
type Rank struct {
	Index   int  // position in the profile, low = worse
	Allowed bool // whether the profile allows this quality
	Known   bool // whether the quality appears in the profile at all
}

// RankOf returns the rank of a quality ID within the profile.
func (p *QualityProfile) RankOf(qualityID int) Rank {
	for i, it := range p.Items {
		if it.Quality != nil && it.Quality.ID == qualityID {
			return Rank{Index: i, Allowed: it.Allowed, Known: true}
		}
		for _, sub := range it.Items {
			if sub.Quality != nil && sub.Quality.ID == qualityID {
				return Rank{Index: i, Allowed: it.Allowed, Known: true}
			}
		}
	}
	return Rank{Index: -1}
}

// RankOfName returns the rank of a quality or quality group, looked up by name
// (case-insensitive), within the profile.
func (p *QualityProfile) RankOfName(name string) Rank {
	for i, it := range p.Items {
		if len(it.Items) > 0 && strings.EqualFold(it.Name, name) {
			return Rank{Index: i, Allowed: it.Allowed, Known: true}
		}
		if it.Quality != nil && strings.EqualFold(it.Quality.Name, name) {
			return Rank{Index: i, Allowed: it.Allowed, Known: true}
		}
		for _, sub := range it.Items {
			if sub.Quality != nil && strings.EqualFold(sub.Quality.Name, name) {
				return Rank{Index: i, Allowed: it.Allowed, Known: true}
			}
		}
	}
	return Rank{Index: -1}
}

// CutoffIndex returns the rank index of the profile's cutoff. The cutoff refers
// to a quality ID for single items and to the group ID for groups.
func (p *QualityProfile) CutoffIndex() int {
	for i, it := range p.Items {
		if len(it.Items) > 0 && it.ID == p.Cutoff {
			return i
		}
		if it.Quality != nil && len(it.Items) == 0 && it.Quality.ID == p.Cutoff {
			return i
		}
	}
	return len(p.Items) - 1
}
