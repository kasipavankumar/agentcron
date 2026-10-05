// Package sched holds the scheduling math: parsing cron expressions and
// deciding, from a job's anchor time and the current time, whether to fire.
// Everything here is pure except LoadState/SaveState.
package sched

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/kasipavankumar/agentcron/internal/fsutil"
)

// Schedule yields fire times.
type Schedule interface {
	Next(time.Time) time.Time
}

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// Parse parses a 5-field cron expression or a descriptor (@daily, @hourly,
// @every 2h, ...). tz is an IANA zone name; empty means local time.
func Parse(expr, tz string) (Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("empty schedule")
	}
	if strings.HasPrefix(expr, "CRON_TZ=") || strings.HasPrefix(expr, "TZ=") {
		return nil, fmt.Errorf("set the timezone with tz, not inside the schedule")
	}
	if tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return nil, fmt.Errorf("invalid tz %q: %w", tz, err)
		}
		if !strings.HasPrefix(expr, "@every") {
			expr = "CRON_TZ=" + tz + " " + expr
		}
	}
	s, err := parser.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid schedule %q: %w", strings.TrimPrefix(expr, "CRON_TZ="+tz+" "), err)
	}
	return s, nil
}

// maxScan bounds how many missed fires are counted, so a minutely job that
// was down for months doesn't spin.
const maxScan = 100000

// Due returns the latest fire time in (anchor, now] and how many fires fall
// in that range (capped at maxScan). ok is false if none are due.
func Due(s Schedule, anchor, now time.Time) (latest time.Time, count int, ok bool) {
	t := s.Next(anchor)
	for !t.IsZero() && !t.After(now) {
		latest = t
		count++
		if count >= maxScan {
			break
		}
		t = s.Next(t)
	}
	return latest, count, count > 0
}

// Decision is what the daemon should do for a job right now.
type Decision struct {
	// Fire: start a run for ScheduledFor.
	Fire bool
	// Advance: record ScheduledFor as handled without running (catchup=skip).
	Advance      bool
	ScheduledFor time.Time
	// Fires that are covered by this decision but won't get their own run.
	Missed int
	// Late: the fire is older than the grace period (the daemon was down,
	// the machine was asleep, or the job was waiting for a free slot).
	Late bool
}

// Grace is how late a fire can be and still count as on time.
const Grace = 2 * time.Minute

// Decide applies the catch-up policy ("once" or "skip").
func Decide(s Schedule, anchor, now time.Time, catchup string) Decision {
	latest, count, ok := Due(s, anchor, now)
	if !ok {
		return Decision{}
	}
	d := Decision{ScheduledFor: latest, Missed: count - 1, Late: now.Sub(latest) > Grace}
	if d.Late && catchup == "skip" {
		d.Advance = true
		d.Missed = count
		return d
	}
	d.Fire = true
	return d
}

// State is sched.json, written only by the daemon.
type State struct {
	LastScheduled time.Time `json:"last_scheduled"`
	LastFired     time.Time `json:"last_fired,omitempty"`
	LastNote      string    `json:"last_note,omitempty"`
}

func LoadState(path string) (State, error) {
	var st State
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	err = json.Unmarshal(data, &st)
	return st, err
}

func SaveState(path string, st State) error {
	return fsutil.WriteJSONAtomic(path, st)
}
