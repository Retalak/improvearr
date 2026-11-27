package engine

import (
	"testing"

	"github.com/Retalak/improvearr/internal/arr"
)

func q(id int, name string) *arr.Quality { return &arr.Quality{ID: id, Name: name} }

// profile: SDTV < [WEBDL-720p, WEBRip-720p] < WEBDL-1080p (cutoff) < Bluray-2160p (not allowed)
func testProfile() *arr.QualityProfile {
	return &arr.QualityProfile{
		Name: "HD", UpgradeAllowed: true, Cutoff: 3,
		MinFormatScore: 0, CutoffFormatScore: 100, MinUpgradeFormatScore: 10,
		Items: []arr.ProfileItem{
			{Quality: q(1, "SDTV"), Allowed: true},
			{ID: 1000, Name: "720p", Allowed: true, Items: []arr.ProfileItem{
				{Quality: q(5, "WEBDL-720p")}, {Quality: q(14, "WEBRip-720p")},
			}},
			{Quality: q(3, "WEBDL-1080p"), Allowed: true},
			{Quality: q(19, "Bluray-2160p"), Allowed: false},
		},
	}
}

func file(id int, name string, score, version int) *arr.MediaFile {
	return &arr.MediaFile{Quality: arr.QualityModel{Quality: *q(id, name), Revision: arr.Revision{Version: version}}, CustomFormatScore: score}
}

func rel(id int, name string, score, version int) *arr.ParsedRelease {
	return &arr.ParsedRelease{Quality: arr.QualityModel{Quality: *q(id, name), Revision: arr.Revision{Version: version}}, CustomFormatScore: score}
}

func TestEvaluateUpgrade(t *testing.T) {
	p := testProfile()
	cases := []struct {
		name    string
		cur     *arr.MediaFile
		rel     *arr.ParsedRelease
		minGain int
		want    bool
	}{
		{"better quality", file(1, "SDTV", 0, 1), rel(5, "WEBDL-720p", 0, 1), 0, true},
		{"worse quality", file(3, "WEBDL-1080p", 0, 1), rel(5, "WEBDL-720p", 50, 1), 0, false},
		{"same group, no score gain", file(5, "WEBDL-720p", 20, 1), rel(14, "WEBRip-720p", 25, 1), 0, false},
		{"same group, score gain", file(5, "WEBDL-720p", 20, 1), rel(14, "WEBRip-720p", 30, 1), 0, true},
		{"extra min gain blocks", file(5, "WEBDL-720p", 20, 1), rel(14, "WEBRip-720p", 30, 1), 50, false},
		{"repack", file(5, "WEBDL-720p", 0, 1), rel(5, "WEBDL-720p", 0, 2), 0, true},
		{"not allowed quality", file(1, "SDTV", 0, 1), rel(19, "Bluray-2160p", 0, 1), 0, false},
		{"cutoff met", file(3, "WEBDL-1080p", 100, 1), rel(3, "WEBDL-1080p", 500, 1), 0, false},
		{"quality cutoff met, score not", file(3, "WEBDL-1080p", 40, 1), rel(3, "WEBDL-1080p", 90, 1), 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := EvaluateUpgrade(p, c.cur, c.rel, EvalOptions{MinFormatScoreGain: c.minGain})
			if v.Upgrade != c.want {
				t.Fatalf("got %v (%s), want %v", v.Upgrade, v.Reason, c.want)
			}
		})
	}

	p.UpgradeAllowed = false
	if EvaluateUpgrade(p, file(1, "SDTV", 0, 1), rel(3, "WEBDL-1080p", 0, 1), EvalOptions{}).Upgrade {
		t.Fatal("upgrades disabled in profile should block")
	}
	if !EvaluateUpgrade(p, file(1, "SDTV", 0, 1), rel(3, "WEBDL-1080p", 0, 1), EvalOptions{IgnoreUpgradeAllowed: true}).Upgrade {
		t.Fatal("import mode should ignore the profile's upgrades-allowed flag")
	}
}

func TestEvaluatePropersAndRepacks(t *testing.T) {
	p := testProfile()
	cur := file(5, "WEBDL-720p", 20, 1)
	cases := []struct {
		name, setting string
		rel           *arr.ParsedRelease
		want, repack  bool
		reason        string
	}{
		{"prefer: repack", arr.PropersPreferAndUpgrade, rel(5, "WEBDL-720p", 20, 2), true, true, "proper/repack of the same quality"},
		{"default: repack", "", rel(5, "WEBDL-720p", 20, 2), true, true, "proper/repack of the same quality"},
		{"prefer: older revision", arr.PropersPreferAndUpgrade, rel(5, "WEBDL-720p", 50, 0), false, false, "older revision than the existing file"},
		{"do not prefer: repack", arr.PropersDoNotPrefer, rel(5, "WEBDL-720p", 20, 2), false, false,
			"repacks not preferred; custom format score gain +0 is below the required 10"},
		{"do not prefer: repack with score gain", arr.PropersDoNotPrefer, rel(5, "WEBDL-720p", 40, 2), true, false,
			"repacks not preferred; custom format score 20 → 40 (+20)"},
		{"do not upgrade: repack", arr.PropersDoNotUpgrade, rel(5, "WEBDL-720p", 20, 2), false, false,
			"repacks not preferred; custom format score gain +0 is below the required 10"},
		{"do not prefer: older revision with score gain", arr.PropersDoNotPrefer, rel(5, "WEBDL-720p", 40, 0), true, false,
			"custom format score 20 → 40 (+20)"},
		{"do not prefer: better quality", arr.PropersDoNotPrefer, rel(3, "WEBDL-1080p", 0, 2), true, false,
			"better quality WEBDL-1080p > WEBDL-720p (score drops 20 → 0)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := EvaluateUpgrade(p, cur, c.rel, EvalOptions{PropersAndRepacks: c.setting})
			got := noteRepacks(v.RepackNotPreferred, v.Reason)
			if v.Upgrade != c.want || v.Repack != c.repack || got != c.reason {
				t.Fatalf("got upgrade=%v repack=%v %q, want %v %v %q", v.Upgrade, v.Repack, got, c.want, c.repack, c.reason)
			}
		})
	}
}
