// Package fairsched picks which (tenant, queue) flow dispatches next, using
// weighted deficit round robin (architecture §6.4). Every job costs one unit.
//
// DRR in one paragraph: flows with work sit in a ring. When a flow's turn
// starts it earns weight×quantum credit ("deficit"). It dispatches one job per
// unit of credit, then the turn passes on. A flow that empties leaves the ring
// and forfeits leftover credit, so idle flows cannot bank capacity. Over any
// window, each backlogged flow's share converges to weight / Σweights, and the
// error is bounded by one round's worth of credit.
//
// Not safe for concurrent use; the dispatcher owns one Scheduler.
package fairsched

import "fmt"

type flow struct {
	weight  int
	deficit int
	backlog int
	inTurn  bool
	active  bool
}

// Scheduler is a weighted DRR over named flows.
type Scheduler struct {
	quantum int
	flows   map[string]*flow
	ring    []string
	pos     int
}

// New returns a scheduler; quantum is the credit per unit weight per round.
func New(quantum int) *Scheduler {
	if quantum < 1 {
		panic("fairsched: quantum must be >= 1")
	}
	return &Scheduler{quantum: quantum, flows: map[string]*flow{}}
}

// SetWeight sets a flow's weight (1..100, as queues.weight allows).
func (s *Scheduler) SetWeight(name string, w int) error {
	if w < 1 || w > 100 {
		return fmt.Errorf("fairsched: weight %d out of range 1..100", w)
	}
	s.get(name).weight = w
	return nil
}

func (s *Scheduler) get(name string) *flow {
	f, ok := s.flows[name]
	if !ok {
		f = &flow{weight: 1}
		s.flows[name] = f
	}
	return f
}

// Push records n more ready jobs on a flow, activating it if needed.
func (s *Scheduler) Push(name string, n int) {
	if n <= 0 {
		return
	}
	f := s.get(name)
	f.backlog += n
	if !f.active {
		f.active = true
		s.ring = append(s.ring, name)
	}
}

// Backlog reports a flow's pending count.
func (s *Scheduler) Backlog(name string) int {
	if f, ok := s.flows[name]; ok {
		return f.backlog
	}
	return 0
}

func (s *Scheduler) removeAtPos() {
	f := s.flows[s.ring[s.pos]]
	f.active, f.inTurn, f.deficit = false, false, 0
	s.ring = append(s.ring[:s.pos], s.ring[s.pos+1:]...)
	if len(s.ring) > 0 {
		s.pos %= len(s.ring)
	} else {
		s.pos = 0
	}
}

// Next returns the flow that should dispatch one job now. eligible, if non-nil,
// lets the caller veto a flow for this pick (queue paused, at its concurrency
// cap, or out of rate-limit tokens); a vetoed flow's turn ends without spending
// credit. ok is false when no active flow is eligible.
func (s *Scheduler) Next(eligible func(string) bool) (name string, ok bool) {
	vetoes := 0
	for len(s.ring) > 0 {
		name = s.ring[s.pos]
		f := s.flows[name]
		if eligible != nil && !eligible(name) {
			f.inTurn = false
			vetoes++
			if vetoes >= len(s.ring) {
				return "", false
			}
			s.pos = (s.pos + 1) % len(s.ring)
			continue
		}
		if !f.inTurn {
			f.deficit += f.weight * s.quantum
			f.inTurn = true
		}
		if f.deficit >= 1 {
			f.deficit--
			f.backlog--
			if f.backlog == 0 {
				s.removeAtPos()
			} else if f.deficit < 1 {
				f.inTurn = false
				s.pos = (s.pos + 1) % len(s.ring)
			}
			return name, true
		}
		f.inTurn = false
		s.pos = (s.pos + 1) % len(s.ring)
	}
	return "", false
}

// Cancel returns one job of credit to a flow whose dispatch failed after Next
// picked it (e.g. a jobs_one_per_key unique violation), restoring its backlog.
func (s *Scheduler) Cancel(name string) {
	s.Push(name, 1)
}

// Drop removes a flow from the ring and clears its backlog: the dispatcher
// found its queue empty, so the in-memory count had drifted above reality.
// A later Push reactivates it.
func (s *Scheduler) Drop(name string) {
	f, ok := s.flows[name]
	if !ok {
		return
	}
	f.backlog = 0
	if !f.active {
		return
	}
	for i, n := range s.ring {
		if n == name {
			saved := s.pos
			s.pos = i
			s.removeAtPos()
			if saved > i {
				saved--
			}
			if len(s.ring) > 0 {
				s.pos = saved % len(s.ring)
			} else {
				s.pos = 0
			}
			return
		}
	}
}
