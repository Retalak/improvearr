package engine

import (
	"testing"
	"time"

	"github.com/Retalak/improvearr/internal/arr"
	"github.com/Retalak/improvearr/internal/config"
	"github.com/Retalak/improvearr/internal/store"
)

// webProfile has three enabled tiers (WEB 480p < WEB 720p < WEB 1080p) with a
// disabled HDTV-720p between them and a disabled Bluray-2160p on top.
func webProfile() *arr.QualityProfile {
	return &arr.QualityProfile{Items: []arr.ProfileItem{
		{ID: 1001, Name: "WEB 480p", Allowed: true, Items: []arr.ProfileItem{{Quality: q(8, "WEBDL-480p")}, {Quality: q(12, "WEBRip-480p")}}},
		{Quality: q(4, "HDTV-720p"), Allowed: false},
		{ID: 1002, Name: "WEB 720p", Allowed: true, Items: []arr.ProfileItem{{Quality: q(5, "WEBDL-720p")}, {Quality: q(14, "WEBRip-720p")}}},
		{ID: 1003, Name: "WEB 1080p", Allowed: true, Items: []arr.ProfileItem{{Quality: q(3, "WEBDL-1080p")}, {Quality: q(15, "WEBRip-1080p")}}},
		{Quality: q(19, "Bluray-2160p"), Allowed: false},
	}}
}

func TestScaledDelay(t *testing.T) {
	cases := []struct {
		name   string
		factor float64
		files  []int
		want   time.Duration
		scaled bool
	}{
		{"top group", 0.5, []int{15}, 3 * time.Hour, false},
		{"middle group", 0.5, []int{5}, 2*time.Hour + 15*time.Minute, true},
		{"bottom group", 0.5, []int{12}, 90 * time.Minute, true},
		{"disabled quality counts as bottom", 0.5, []int{4}, 90 * time.Minute, true},
		{"unknown quality counts as bottom", 0.5, []int{99}, 90 * time.Minute, true},
		{"worst file of a season pack", 0.5, []int{3, 5, 8}, 90 * time.Minute, true},
		{"factor above 1 inverts", 2, []int{5}, 4*time.Hour + 30*time.Minute, true},
		{"factor above 1 bottom", 2, []int{8}, 6 * time.Hour, true},
		{"factor 1 is off", 1, []int{8}, 3 * time.Hour, false},
		{"unset factor is off", 0, []int{8}, 3 * time.Hour, false},
		{"rounded down to the minute", 0.33, []int{5}, 1*time.Hour + 59*time.Minute, true}, // 3h × 0.665 = 119.7m
		{"no file to compare", 0.5, nil, 3 * time.Hour, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rules := config.Rules{Delay: config.Duration(3 * time.Hour), DelayFactor: tc.factor}
			got, f := scaledDelay(rules, &evaluation{profile: webProfile(), fileQualities: tc.files})
			if got != tc.want || (f != 0) != tc.scaled {
				t.Fatalf("got %v (factor %g), want %v (scaled %t)", got, f, tc.want, tc.scaled)
			}
		})
	}

	// Seven tiers, factor 0.1, 1h delay: 6m at the bottom, then 9m apart.
	p := &arr.QualityProfile{}
	for i := 1; i <= 7; i++ {
		p.Items = append(p.Items, arr.ProfileItem{Quality: q(i, "Q"), Allowed: true})
	}
	rules := config.Rules{Delay: config.Duration(time.Hour), DelayFactor: 0.1}
	for i, want := range []int{6, 15, 24, 33, 42, 51} {
		if got, _ := scaledDelay(rules, &evaluation{profile: p, fileQualities: []int{i + 1}}); got != time.Duration(want)*time.Minute {
			t.Errorf("tier %d: got %v, want %dm", i, got, want)
		}
	}

	// A profile with a single enabled tier keeps the full delay.
	single := &arr.QualityProfile{Items: []arr.ProfileItem{{Quality: q(1, "A"), Allowed: true}, {Quality: q(2, "B")}}}
	if got, f := scaledDelay(config.Rules{Delay: config.Duration(time.Hour), DelayFactor: 0.5},
		&evaluation{profile: single, fileQualities: []int{2}}); got != time.Hour || f != 0 {
		t.Fatalf("single tier: got %v (factor %g)", got, f)
	}
}

// The test profile's enabled tiers are SDTV < 720p < WEBDL-1080p, and the
// existing file is WEBDL-720p (the middle one).
func TestDelayFactorHold(t *testing.T) {
	h := setup(t, "push", config.Rules{Delay: config.Duration(3 * time.Hour), DelayFactor: 0.5}, nil)
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if c.Status != store.StatusHeld || !c.HoldUntil.Equal(h.now.Add(2*time.Hour+15*time.Minute)) || c.DelayFactor != 0.5 {
		t.Fatalf("expected a 2h15m hold with factor 0.5, got %s until %v (factor %g)", c.Status, c.HoldUntil, c.DelayFactor)
	}
	stored := h.get(t, c.ID)
	if stored.DelayFactor != 0.5 || !stored.HoldUntil.Equal(c.HoldUntil) {
		t.Fatalf("delay factor not stored: %+v", stored)
	}

	// A later release joins the hold and its factor, even after the existing
	// file (and so the factor's tier) changed.
	*h.now = h.now.Add(time.Hour)
	h.sonarr.fileQual = "SDTV"
	c2 := h.submit(t, "Show.S01E02.1080p.WEB-DL.GOOD")
	if !c2.HoldUntil.Equal(c.HoldUntil) || c2.DelayFactor != 0.5 {
		t.Fatalf("should join the group's hold: %v (factor %g), want %v", c2.HoldUntil, c2.DelayFactor, c.HoldUntil)
	}
}

func TestDelayFactorOffByDefault(t *testing.T) {
	h := setup(t, "push", config.Rules{Delay: config.Duration(3 * time.Hour), DelayFactor: 1}, nil)
	c := h.submit(t, "Show.S01E02.1080p.WEB-DL")
	if !c.HoldUntil.Equal(h.now.Add(3*time.Hour)) || c.DelayFactor != 0 {
		t.Fatalf("factor 1 should keep the full delay: %v (factor %g)", c.HoldUntil, c.DelayFactor)
	}
}
