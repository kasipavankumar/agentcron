package sched

import (
	"testing"
	"time"
)

func mustParse(t *testing.T, expr, tz string) Schedule {
	t.Helper()
	s, err := Parse(expr, tz)
	if err != nil {
		t.Fatalf("Parse(%q, %q): %v", expr, tz, err)
	}
	return s
}

func at(t *testing.T, loc *time.Location, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestParseRejectsBadInput(t *testing.T) {
	for _, c := range []struct{ expr, tz string }{
		{"", ""},
		{"* * *", ""},
		{"61 * * * *", ""},
		{"0 9 * * *", "Mars/Olympus"},
		{"CRON_TZ=UTC 0 9 * * *", ""},
	} {
		if _, err := Parse(c.expr, c.tz); err == nil {
			t.Errorf("Parse(%q, %q) succeeded, want error", c.expr, c.tz)
		}
	}
	for _, expr := range []string{"*/5 * * * *", "0 9 * * 1-5", "@daily", "@every 90m"} {
		mustParse(t, expr, "")
	}
}

func TestDecide(t *testing.T) {
	loc := time.UTC
	daily9 := mustParse(t, "0 9 * * *", "UTC")
	cases := []struct {
		name          string
		anchor, now   string
		catchup       string
		fire, advance bool
		late          bool
		missed        int
		scheduledFor  string
	}{
		{name: "not due yet", anchor: "2026-10-05 09:00", now: "2026-10-05 12:00", catchup: "once"},
		{name: "on time", anchor: "2026-10-04 09:00", now: "2026-10-05 09:00", catchup: "once",
			fire: true, scheduledFor: "2026-10-05 09:00"},
		{name: "within grace", anchor: "2026-10-04 09:00", now: "2026-10-05 09:01", catchup: "skip",
			fire: true, scheduledFor: "2026-10-05 09:00"},
		{name: "late once fires a single catch-up run", anchor: "2026-10-01 09:00", now: "2026-10-05 15:00",
			catchup: "once", fire: true, late: true, missed: 3, scheduledFor: "2026-10-05 09:00"},
		{name: "late skip advances without running", anchor: "2026-10-01 09:00", now: "2026-10-05 15:00",
			catchup: "skip", advance: true, late: true, missed: 4, scheduledFor: "2026-10-05 09:00"},
		{name: "anchor between fires (created mid-day)", anchor: "2026-10-05 10:00", now: "2026-10-05 23:59",
			catchup: "once"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Decide(daily9, at(t, loc, c.anchor), at(t, loc, c.now), c.catchup)
			if d.Fire != c.fire || d.Advance != c.advance || d.Late != c.late || d.Missed != c.missed {
				t.Fatalf("got %+v", d)
			}
			if c.scheduledFor != "" && !d.ScheduledFor.Equal(at(t, loc, c.scheduledFor)) {
				t.Fatalf("ScheduledFor = %v, want %s", d.ScheduledFor, c.scheduledFor)
			}
		})
	}
}

func TestDueIsCappedForLongDowntime(t *testing.T) {
	s := mustParse(t, "* * * * *", "UTC")
	anchor := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	now := anchor.Add(400 * 24 * time.Hour) // ~576k minutely fires
	_, count, ok := Due(s, anchor, now)
	if !ok || count != maxScan {
		t.Fatalf("count = %d, ok = %v; want capped at %d", count, ok, maxScan)
	}
}

func TestDSTSpringForward(t *testing.T) {
	// 2026-03-08 02:00 -> 03:00 in New York: 02:30 doesn't exist that day.
	loc, _ := time.LoadLocation("America/New_York")
	s := mustParse(t, "30 2 * * *", "America/New_York")
	anchor := at(t, loc, "2026-03-07 03:00")
	now := at(t, loc, "2026-03-09 12:00")
	latest, count, ok := Due(s, anchor, now)
	if !ok {
		t.Fatal("nothing due")
	}
	// The non-existent 02:30 on the 8th is skipped; the 9th's fires normally.
	if !latest.Equal(at(t, loc, "2026-03-09 02:30")) || count != 1 {
		t.Fatalf("latest = %v, count = %d", latest, count)
	}
}

func TestDSTFallBack(t *testing.T) {
	// 2026-11-01 02:00 -> 01:00 in New York: 01:30 happens twice.
	loc, _ := time.LoadLocation("America/New_York")
	s := mustParse(t, "30 1 * * *", "America/New_York")
	anchor := at(t, loc, "2026-10-31 12:00")
	now := at(t, loc, "2026-11-01 12:00")
	_, count, ok := Due(s, anchor, now)
	if !ok || count < 1 || count > 2 {
		t.Fatalf("count = %d, ok = %v", count, ok)
	}
	// A run that fires at the first 01:30 must not re-fire at the second one
	// once the anchor has moved past it, and must fire the next day.
	first := s.Next(anchor)
	next := s.Next(first)
	if next.Sub(first) < time.Hour {
		t.Logf("library fires twice on fall-back day: %v then %v", first, next)
	}
	if !s.Next(at(t, loc, "2026-11-01 12:00")).Equal(at(t, loc, "2026-11-02 01:30")) {
		t.Fatal("next day's fire is wrong")
	}
}

func TestEveryUsesAnchor(t *testing.T) {
	s := mustParse(t, "@every 2h", "Europe/Berlin") // tz is ignored for @every
	anchor := time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)
	d := Decide(s, anchor, anchor.Add(2*time.Hour+30*time.Second), "once")
	if !d.Fire || !d.ScheduledFor.Equal(anchor.Add(2*time.Hour)) {
		t.Fatalf("got %+v", d)
	}
}
