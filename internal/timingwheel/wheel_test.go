package timingwheel

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func TestBasicFire(t *testing.T) {
	w := New[string](100*time.Millisecond, 600, t0)
	if !w.Add("a", t0.Add(250*time.Millisecond)) {
		t.Fatal("Add within horizon rejected")
	}
	if got := w.Advance(t0.Add(200 * time.Millisecond)); len(got) != 0 {
		t.Fatalf("fired early: %v", got)
	}
	if got := w.Advance(t0.Add(300 * time.Millisecond)); len(got) != 1 || got[0] != "a" {
		t.Fatalf("got %v, want [a]", got)
	}
	if w.Len() != 0 {
		t.Fatal("wheel not empty after fire")
	}
}

func TestBeyondHorizonRejected(t *testing.T) {
	w := New[int](100*time.Millisecond, 600, t0)
	if w.Add(1, t0.Add(61*time.Second)) {
		t.Fatal("deadline beyond 60 s horizon accepted")
	}
	if !w.Add(2, t0.Add(60*time.Second)) {
		t.Fatal("deadline exactly at horizon rejected")
	}
}

func TestRemoveAndReplace(t *testing.T) {
	w := New[int](time.Second, 10, t0)
	w.Add(1, t0.Add(2*time.Second))
	w.Add(1, t0.Add(5*time.Second)) // replace
	if got := w.Advance(t0.Add(3 * time.Second)); len(got) != 0 {
		t.Fatalf("replaced deadline fired at old time: %v", got)
	}
	if !w.Remove(1) || w.Remove(1) {
		t.Fatal("Remove should succeed once")
	}
	if got := w.Advance(t0.Add(9 * time.Second)); len(got) != 0 {
		t.Fatalf("removed timer fired: %v", got)
	}
}

func TestPastDeadlineFiresNextAdvance(t *testing.T) {
	w := New[int](time.Second, 10, t0)
	w.Advance(t0.Add(5 * time.Second))
	w.Add(7, t0.Add(1*time.Second))
	if got := w.Advance(t0.Add(6 * time.Second)); len(got) != 1 {
		t.Fatalf("past deadline did not fire: %v", got)
	}
}

// Property (architecture §13): every timer fires exactly once and never before its
// deadline, regardless of how irregularly Advance is called (including jumps
// larger than the whole wheel, as after a long GC pause).
func TestFiresOnceNeverEarly(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tick := time.Duration(rapid.IntRange(1, 200).Draw(t, "tickMs")) * time.Millisecond
		nslots := rapid.IntRange(1, 64).Draw(t, "slots")
		w := New[int](tick, nslots, t0)
		now := t0
		deadline := map[int]time.Time{}
		fired := map[int]int{}
		nextKey := 0

		for range rapid.IntRange(1, 200).Draw(t, "steps") {
			if rapid.Bool().Draw(t, "add") {
				at := now.Add(time.Duration(rapid.Int64Range(-int64(tick), int64(w.Horizon())).Draw(t, "offset")))
				if w.Add(nextKey, at) {
					deadline[nextKey] = at
				}
				nextKey++
			} else {
				now = now.Add(time.Duration(rapid.Int64Range(0, 3*int64(w.Horizon())).Draw(t, "advance")))
				for _, k := range w.Advance(now) {
					fired[k]++
					if now.Before(deadline[k]) {
						t.Fatalf("key %d fired at %v before deadline %v", k, now, deadline[k])
					}
				}
			}
		}
		// Drain.
		now = now.Add(2 * w.Horizon())
		for _, k := range w.Advance(now) {
			fired[k]++
		}
		for k := range deadline {
			if fired[k] != 1 {
				t.Fatalf("key %d fired %d times", k, fired[k])
			}
		}
		if w.Len() != 0 {
			t.Fatalf("%d timers left after drain", w.Len())
		}
	})
}
