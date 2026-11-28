package config

import (
	"testing"
	"time"
)

func TestScheduleAllows(t *testing.T) {
	s := Schedule{Timezone: "UTC", Windows: []Window{
		{Days: []string{"fri"}, Start: "23:00", End: "02:00"},
		{Start: "09:00", End: "10:00"},
	}}
	if err := (Rules{Missing: "ignore", Playback: Playback{Scope: "item"}, DelayFactor: 1, PackMinUpgradePercent: 50, Schedule: Schedule{Gate: "import", Timezone: s.Timezone, Windows: s.Windows}}).Validate(); err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04 Mon", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := map[string]bool{
		"2026-11-20 23:30 Fri": true,  // inside wrap window, start day
		"2026-11-21 01:59 Sat": true,  // inside wrap window, next morning
		"2026-11-21 02:00 Sat": false, // end is exclusive
		"2026-11-21 23:30 Sat": false, // wrap window is Friday only
		"2026-11-19 01:00 Thu": false,
		"2026-11-19 09:15 Thu": true, // daily window
	}
	for ts, want := range cases {
		if got := s.Allows(at(ts)); got != want {
			t.Errorf("%s: got %v want %v", ts, got, want)
		}
	}
	if !(Schedule{}).Allows(time.Now()) {
		t.Error("empty schedule should allow everything")
	}
}
