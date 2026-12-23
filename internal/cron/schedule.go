package cron

import (
	"errors"
	"fmt"
	"time"
)

// Schedule is a compiled expression: one bitset per field.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	// domStar/dowStar follow Vixie cron: a day field counts as "unrestricted"
	// when its first character is '*'. If either day field is unrestricted, a
	// day must match both; if both are restricted, matching either is enough
	// ("0 0 1 * MON" = the 1st of the month OR any Monday).
	domStar, dowStar bool
	ast              *AST
}

// Parse parses and compiles an expression.
func Parse(expr string) (*Schedule, error) {
	a, err := ParseAST(expr)
	if err != nil {
		return nil, err
	}
	s := &Schedule{ast: a}
	sets := [5]*uint64{&s.minute, &s.hour, &s.dom, &s.month, &s.dow}
	for i, f := range a.Fields {
		for _, it := range f.Items {
			step := max(it.Step, 1)
			for v := it.Lo; v <= it.Hi; v += step {
				*sets[i] |= 1 << uint(v)
			}
		}
	}
	if s.dow&(1<<7) != 0 { // 7 = Sunday
		s.dow = s.dow&^(1<<7) | 1
	}
	s.domStar = a.Fields[2].Items[0].Star
	s.dowStar = a.Fields[4].Items[0].Star
	if _, err := s.Next(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC); err != nil {
		return nil, &ParseError{Msg: "expression never fires (e.g. 30 February)"}
	}
	return s, nil
}

// AST returns the parsed syntax tree.
func (s *Schedule) AST() *AST { return s.ast }

func (s *Schedule) dayMatches(y int, m time.Month, d int) bool {
	if s.month&(1<<uint(m)) == 0 {
		return false
	}
	domOK := s.dom&(1<<uint(d)) != 0
	wd := time.Date(y, m, d, 12, 0, 0, 0, time.UTC).Weekday()
	dowOK := s.dow&(1<<uint(wd)) != 0
	if s.domStar || s.dowStar {
		return domOK && dowOK
	}
	return domOK || dowOK
}

// Note explains how a fire time was mapped from wall-clock to an instant.
type Note int

const (
	NoteNone Note = iota
	// NoteGap: the wall time does not exist (spring-forward); the fire moved
	// to the first instant after the gap.
	NoteGap
	// NoteAmbiguous: the wall time occurs twice (fall-back); it fires only at
	// the first occurrence.
	NoteAmbiguous
)

// Fire is one computed fire time.
type Fire struct {
	At   time.Time
	Wall string // the scheduled wall-clock time, "2006-01-02 15:04"
	Note Note
}

// ErrNoFire means no fire time exists within the search window.
var ErrNoFire = errors.New("cron: no fire time within search window")

// searchDays bounds the search; 8 years covers "0 0 29 2 *" across a skipped
// leap year (e.g. 2096 -> 2104).
const searchDays = 8*366 + 1

// Next returns the first fire strictly after `after`, evaluated in loc.
//
// DST semantics (architecture §6.6, ADR-007):
//   - a wall time inside a spring-forward gap fires at the first instant after
//     the gap (e.g. 02:30 on the New York spring-forward day fires at 03:00 EDT);
//   - a wall time that occurs twice fires once, at its first occurrence.
//
// Because candidates are walked in wall-clock order and must be strictly after
// `after`, several gap times that map to the same instant fire once.
func (s *Schedule) Next(after time.Time, loc *time.Location) (Fire, error) {
	la := after.In(loc)
	y, m, d := la.Date()
	for i := 0; i < searchDays; i++ {
		day := time.Date(y, m, d+i, 0, 0, 0, 0, time.UTC) // civil-date arithmetic, DST-free
		cy, cm, cd := day.Date()
		if !s.dayMatches(cy, cm, cd) {
			continue
		}
		for h := 0; h < 24; h++ {
			if s.hour&(1<<uint(h)) == 0 {
				continue
			}
			for mi := 0; mi < 60; mi++ {
				if s.minute&(1<<uint(mi)) == 0 {
					continue
				}
				// Cheap skip: zone offsets lie within [-12h, +14h], so a wall time
				// more than a day before `after` cannot map to an instant after it.
				if time.Date(cy, cm, cd, h, mi, 0, 0, time.UTC).Unix()+26*3600 < after.Unix() {
					continue
				}
				at, note := wallToInstant(cy, cm, cd, h, mi, loc)
				if at.After(after) {
					return Fire{At: at, Wall: fmt.Sprintf("%04d-%02d-%02d %02d:%02d", cy, cm, cd, h, mi), Note: note}, nil
				}
			}
		}
	}
	return Fire{}, ErrNoFire
}

// NextN returns the next n fires after `after`.
func (s *Schedule) NextN(after time.Time, loc *time.Location, n int) ([]Fire, error) {
	out := make([]Fire, 0, n)
	for len(out) < n {
		f, err := s.Next(after, loc)
		if err != nil {
			return out, err
		}
		out = append(out, f)
		after = f.At
	}
	return out, nil
}

// wallToInstant maps a civil wall time in loc to the instant it fires at.
func wallToInstant(y int, m time.Month, d, h, mi int, loc *time.Location) (time.Time, Note) {
	wall := time.Date(y, m, d, h, mi, 0, 0, time.UTC) // wall clock as if UTC
	ws := wall.Unix()
	// Any instant whose local wall clock equals `wall` is ws - offset for an
	// offset in effect near that date. Transitions are months apart in every
	// real zone, so offsets sampled ±1 day away cover both sides of one.
	var hits []int64
	seen := map[int]bool{}
	for _, probe := range []int64{ws - 86400, ws, ws + 86400} {
		_, off := time.Unix(probe, 0).In(loc).Zone()
		if seen[off] {
			continue
		}
		seen[off] = true
		cand := ws - int64(off)
		t := time.Unix(cand, 0).In(loc)
		if t.Year() == y && t.Month() == m && t.Day() == d && t.Hour() == h && t.Minute() == mi {
			hits = append(hits, cand)
		}
	}
	switch len(hits) {
	case 1:
		return time.Unix(hits[0], 0).In(loc), NoteNone
	case 0:
		return gapEnd(ws, loc), NoteGap
	default:
		first := min(hits[0], hits[1])
		return time.Unix(first, 0).In(loc), NoteAmbiguous
	}
}

// gapEnd finds the transition instant that ends the gap containing wall time
// ws: the first instant whose local wall clock is later than ws.
func gapEnd(ws int64, loc *time.Location) time.Time {
	// The answer lies within a day of ws - offset; binary search on seconds for
	// the first instant whose wall clock (as Unix-as-UTC) exceeds ws.
	wallOf := func(u int64) int64 {
		_, off := time.Unix(u, 0).In(loc).Zone()
		return u + int64(off)
	}
	lo, hi := ws-2*86400, ws+2*86400
	for lo < hi {
		mid := lo + (hi-lo)/2
		if wallOf(mid) > ws {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return time.Unix(lo, 0).In(loc)
}
