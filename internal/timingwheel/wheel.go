// Package timingwheel is the in-memory index of jobs due within the next
// horizon (architecture §6.3: 100 ms ticks × 600 slots = 60 s) for owned partitions.
//
// It is deliberately clock-free: callers pass "now" to Advance. In production
// a ticker drives it; in tests we drive it with synthetic times, which makes
// the "never early, fires exactly once" property checkable.
//
// Not safe for concurrent use; the owning partition loop serialises access.
package timingwheel

import "time"

// Wheel is a single-level timing wheel with O(1) Add, Remove and per-tick
// expiry. Anything further out than the horizon is rejected and stays in
// Postgres until a later refill pulls it in.
type Wheel[K comparable] struct {
	tick  time.Duration
	start time.Time
	cur   int64 // last tick index processed
	slots []map[K]struct{}
	index map[K]int64 // key -> absolute tick index it fires at
}

// New creates a wheel whose tick 0 is at start.
func New[K comparable](tick time.Duration, nslots int, start time.Time) *Wheel[K] {
	if tick <= 0 || nslots <= 0 {
		panic("timingwheel: tick and nslots must be positive")
	}
	s := make([]map[K]struct{}, nslots)
	for i := range s {
		s[i] = make(map[K]struct{})
	}
	return &Wheel[K]{tick: tick, start: start, slots: s, index: make(map[K]int64)}
}

// Horizon is the furthest-out deadline the wheel accepts, relative to the
// last processed tick.
func (w *Wheel[K]) Horizon() time.Duration { return w.tick * time.Duration(len(w.slots)) }

// Len is the number of pending timers.
func (w *Wheel[K]) Len() int { return len(w.index) }

// Add schedules key to fire at `at`. Re-adding a key replaces its deadline.
// It returns false (and stores nothing) when `at` is beyond the horizon.
// Deadlines in the past fire on the next Advance.
func (w *Wheel[K]) Add(key K, at time.Time) bool {
	// ceil((at-start)/tick): rounding *up* guarantees a timer never fires early.
	d := at.Sub(w.start)
	idx := int64(d / w.tick)
	if d%w.tick > 0 {
		idx++
	}
	if idx <= w.cur {
		idx = w.cur + 1
	}
	if idx-w.cur > int64(len(w.slots)) {
		return false
	}
	w.Remove(key)
	w.slots[idx%int64(len(w.slots))][key] = struct{}{}
	w.index[key] = idx
	return true
}

// Remove cancels a timer; it reports whether the key was pending.
func (w *Wheel[K]) Remove(key K) bool {
	idx, ok := w.index[key]
	if !ok {
		return false
	}
	delete(w.slots[idx%int64(len(w.slots))], key)
	delete(w.index, key)
	return true
}

// Advance processes every tick up to now and returns the keys that expired,
// in deadline order (unordered within one tick).
func (w *Wheel[K]) Advance(now time.Time) []K {
	target := int64(now.Sub(w.start) / w.tick)
	if target <= w.cur {
		return nil
	}
	var fired []K
	n := int64(len(w.slots))
	// Every pending index lies in (cur, cur+n], so at most n slots need visiting
	// even when now has jumped far ahead (e.g. after a GC pause).
	last := min(target, w.cur+n)
	for t := w.cur + 1; t <= last; t++ {
		slot := w.slots[t%n]
		for k := range slot {
			if w.index[k] == t {
				fired = append(fired, k)
				delete(slot, k)
				delete(w.index, k)
			}
		}
	}
	w.cur = target
	return fired
}
