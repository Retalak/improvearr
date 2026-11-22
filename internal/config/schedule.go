package config

import (
	"fmt"
	"strings"
	"time"
)

type compiledWindow struct {
	days       map[time.Weekday]bool // nil = every day
	start, end int                   // minutes since midnight
}

var weekdays = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("invalid time %q (want HH:MM)", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func (s Schedule) location() (*time.Location, error) {
	if s.Timezone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(s.Timezone)
}

func (s Schedule) compile() ([]compiledWindow, error) {
	if _, err := s.location(); err != nil {
		return nil, err
	}
	out := make([]compiledWindow, 0, len(s.Windows))
	for _, w := range s.Windows {
		cw := compiledWindow{}
		var err error
		if cw.start, err = parseClock(w.Start); err != nil {
			return nil, err
		}
		if cw.end, err = parseClock(w.End); err != nil {
			return nil, err
		}
		if len(w.Days) > 0 {
			cw.days = map[time.Weekday]bool{}
			for _, d := range w.Days {
				wd, ok := weekdays[strings.ToLower(d)[:min(3, len(d))]]
				if !ok {
					return nil, fmt.Errorf("invalid day %q", d)
				}
				cw.days[wd] = true
			}
		}
		out = append(out, cw)
	}
	return out, nil
}

// Allows reports whether t falls inside any configured window. With no windows,
// every time is allowed. A window whose end is before its start wraps past
// midnight and belongs to the day it starts on (fri 23:00-02:00 covers Sat 01:00).
func (s Schedule) Allows(t time.Time) bool {
	if len(s.Windows) == 0 {
		return true
	}
	windows, err := s.compile()
	if err != nil {
		return false // validated at load time; fail closed
	}
	loc, _ := s.location()
	t = t.In(loc)
	mins := t.Hour()*60 + t.Minute()
	today, yesterday := t.Weekday(), (t.Weekday()+6)%7
	for _, w := range windows {
		dayOK := func(d time.Weekday) bool { return w.days == nil || w.days[d] }
		switch {
		case w.start == w.end: // whole day
			if dayOK(today) {
				return true
			}
		case w.start < w.end:
			if dayOK(today) && mins >= w.start && mins < w.end {
				return true
			}
		default: // wraps midnight
			if dayOK(today) && mins >= w.start {
				return true
			}
			if dayOK(yesterday) && mins < w.end {
				return true
			}
		}
	}
	return false
}

// GatesDownload reports whether the schedule restricts starting downloads.
func (s Schedule) GatesDownload() bool { return s.Gate == "download" || s.Gate == "both" }

// GatesImport reports whether the schedule restricts imports (and pushes in push mode).
func (s Schedule) GatesImport() bool { return s.Gate == "" || s.Gate == "import" || s.Gate == "both" }
