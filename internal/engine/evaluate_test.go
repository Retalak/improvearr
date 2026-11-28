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

func TestIgnoreRevisions(t *testing.T) {
	cases := []struct {
		setting    string
		importMode bool
		want       bool
	}{
		{"", false, false}, {"", true, false},
		{arr.PropersPreferAndUpgrade, false, false}, {arr.PropersPreferAndUpgrade, true, false},
		{arr.PropersDoNotPrefer, false, true}, {arr.PropersDoNotPrefer, true, true},
		// The *arr rejects pushed propers/repacks, but its import still takes them.
		{arr.PropersDoNotUpgrade, false, true}, {arr.PropersDoNotUpgrade, true, false},
	}
	for _, c := range cases {
		if got := ignoreRevisions(c.setting, c.importMode); got != c.want {
			t.Errorf("ignoreRevisions(%q, import=%v) = %v, want %v", c.setting, c.importMode, got, c.want)
		}
	}
}

func TestEvaluatePropersAndRepacks(t *testing.T) {
	p := testProfile()
	cur := file(5, "WEBDL-720p", 20, 1)
	cases := []struct {
		name         string
		ignore       bool
		rel          *arr.ParsedRelease
		want, repack bool
		reason       string
	}{
		{"repack", false, rel(5, "WEBDL-720p", 20, 2), true, true, "proper/repack of the same quality"},
		{"older revision", false, rel(5, "WEBDL-720p", 50, 0), false, false, "older revision than the existing file"},
		{"newer revision of another quality in the group", false, rel(14, "WEBRip-720p", 20, 2), true, false,
			"newer revision of an equal quality (WEBDL-720p → WEBRip-720p)"},
		{"ignored: repack", true, rel(5, "WEBDL-720p", 20, 2), false, false,
			"repacks not preferred; custom format score gain +0 is below the required 10"},
		{"ignored: repack with score gain", true, rel(5, "WEBDL-720p", 40, 2), true, false,
			"repacks not preferred; custom format score 20 → 40 (+20)"},
		{"ignored: older revision with score gain", true, rel(5, "WEBDL-720p", 40, 0), true, false,
			"custom format score 20 → 40 (+20)"},
		{"ignored: better quality", true, rel(3, "WEBDL-1080p", 0, 2), true, false,
			"better quality WEBDL-1080p > WEBDL-720p (score drops 20 → 0)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := EvaluateUpgrade(p, cur, c.rel, EvalOptions{IgnoreRevisions: c.ignore})
			got := noteRepacks(v.RepackNotPreferred, v.Reason)
			if v.Upgrade != c.want || v.Repack != c.repack || got != c.reason {
				t.Fatalf("got upgrade=%v repack=%v %q, want %v %v %q", v.Upgrade, v.Repack, got, c.want, c.repack, c.reason)
			}
		})
	}
}

// The *arrs take a proper/repack of the exact quality past the cutoff and with
// upgrades off; improvearr has to as well.
func TestEvaluateRepackExemptions(t *testing.T) {
	p := testProfile()
	atCutoff := file(3, "WEBDL-1080p", 100, 1)
	if v := EvaluateUpgrade(p, atCutoff, rel(3, "WEBDL-1080p", 100, 2), EvalOptions{}); !v.Upgrade || !v.Repack {
		t.Fatalf("a repack of a file at cutoff should be an upgrade, got %+v", v)
	}
	if v := EvaluateUpgrade(p, atCutoff, rel(3, "WEBDL-1080p", 100, 2), EvalOptions{IgnoreRevisions: true}); v.Upgrade {
		t.Fatalf("with revisions ignored the cutoff applies, got %+v", v)
	}

	p.UpgradeAllowed = false
	cur := file(5, "WEBDL-720p", 0, 1)
	if v := EvaluateUpgrade(p, cur, rel(5, "WEBDL-720p", 0, 2), EvalOptions{}); !v.Upgrade || !v.Repack {
		t.Fatalf("a repack should pass with upgrades off, got %+v", v)
	}
	if v := EvaluateUpgrade(p, cur, rel(14, "WEBRip-720p", 0, 2), EvalOptions{}); v.Upgrade {
		t.Fatalf("a newer revision of another quality is an ordinary upgrade, blocked with upgrades off, got %+v", v)
	}
	if v := EvaluateUpgrade(p, cur, rel(5, "WEBDL-720p", 0, 2), EvalOptions{IgnoreRevisions: true}); v.Upgrade {
		t.Fatalf("with revisions ignored, upgrades off blocks a repack, got %+v", v)
	}
}

// Revisions order by Real first, then Version, as in the *arrs.
func TestEvaluateRevisionOrder(t *testing.T) {
	p := testProfile()
	cur := file(5, "WEBDL-720p", 0, 1)
	cur.Quality.Revision.Real = 1
	if v := EvaluateUpgrade(p, cur, rel(5, "WEBDL-720p", 0, 2), EvalOptions{}); v.Upgrade {
		t.Fatalf("a higher version with a lower real is older, got %+v", v)
	}
	r := rel(5, "WEBDL-720p", 0, 1)
	r.Quality.Revision.Real = 2
	if v := EvaluateUpgrade(p, cur, r, EvalOptions{}); !v.Upgrade || !v.Repack {
		t.Fatalf("a higher real is newer, got %+v", v)
	}
}
