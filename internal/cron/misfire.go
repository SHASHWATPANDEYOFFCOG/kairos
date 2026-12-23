package cron

import (
	"fmt"
	"time"
)

// MisfirePolicy mirrors the misfire_policy enum in the database.
type MisfirePolicy string

const (
	MisfireSkip     MisfirePolicy = "skip"
	MisfireFireOnce MisfirePolicy = "fire_once"
	MisfireFireAll  MisfirePolicy = "fire_all"
)

// FireAllCap bounds catch-up under fire_all (architecture §6.6).
const FireAllCap = 100

// SkipWindow: under skip, the latest due time still fires if it is at most
// this old.
const SkipWindow = time.Minute

// Plan is what the cron firer should do for one schedule right now.
type Plan struct {
	// Fires are the scheduled fire times to insert into cron_fires, oldest
	// first. Each is the *scheduled* time (the cron_fires key), not "now".
	Fires []time.Time
	// NextFireAt is the new value for cron_schedules.next_fire_at: the first
	// fire time strictly after now.
	NextFireAt time.Time
}

// PlanFires computes the fires due between nextFireAt (inclusive) and now
// (inclusive) under policy. nextFireAt must itself be a fire time of s.
//
//   - skip: only the latest due time, and only if it is within SkipWindow of now.
//   - fire_once: one catch-up run, keyed by the latest due time.
//   - fire_all: every due time, keeping the most recent FireAllCap.
func PlanFires(s *Schedule, loc *time.Location, nextFireAt, now time.Time, policy MisfirePolicy) (Plan, error) {
	var due []time.Time
	for t := nextFireAt; !t.After(now); {
		due = append(due, t)
		if policy == MisfireFireAll && len(due) > FireAllCap {
			due = due[1:]
		} else if policy != MisfireFireAll && len(due) > 1 {
			due = due[1:] // only the latest matters
		}
		f, err := s.Next(t, loc)
		if err != nil {
			return Plan{}, err
		}
		t = f.At
	}
	next, err := s.Next(now, loc)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{NextFireAt: next.At}
	if len(due) == 0 {
		return p, nil
	}
	switch policy {
	case MisfireSkip:
		if latest := due[len(due)-1]; now.Sub(latest) <= SkipWindow {
			p.Fires = []time.Time{latest}
		}
	case MisfireFireOnce:
		p.Fires = []time.Time{due[len(due)-1]}
	case MisfireFireAll:
		p.Fires = due
	default:
		return Plan{}, fmt.Errorf("cron: unknown misfire policy %q", policy)
	}
	return p, nil
}

// Preview returns the next n fires and human-readable DST warnings, for
// CronService.PreviewSchedule and DraftSchedule.
func Preview(s *Schedule, loc *time.Location, after time.Time, n int) ([]Fire, []string, error) {
	fires, err := s.NextN(after, loc, n)
	var warns []string
	for _, f := range fires {
		switch f.Note {
		case NoteGap:
			warns = append(warns, fmt.Sprintf("%s does not exist in %s (clocks spring forward); fires at %s instead",
				f.Wall, loc, f.At.Format("15:04 MST")))
		case NoteAmbiguous:
			warns = append(warns, fmt.Sprintf("%s occurs twice in %s (clocks fall back); fires once, at the first occurrence (%s)",
				f.Wall, loc, f.At.Format("15:04 MST")))
		}
	}
	return fires, warns, err
}
