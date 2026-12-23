package fairsched

import (
	"fmt"
	"math"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func TestEmpty(t *testing.T) {
	if _, ok := New(1).Next(nil); ok {
		t.Fatal("Next on empty scheduler returned ok")
	}
}

func TestWeightValidation(t *testing.T) {
	s := New(1)
	if s.SetWeight("a", 0) == nil || s.SetWeight("a", 101) == nil {
		t.Fatal("out-of-range weight accepted")
	}
}

func TestDrainsBacklogExactly(t *testing.T) {
	s := New(1)
	s.Push("a", 3)
	s.Push("b", 2)
	n := 0
	for {
		if _, ok := s.Next(nil); !ok {
			break
		}
		n++
	}
	if n != 5 || s.Backlog("a") != 0 || s.Backlog("b") != 0 {
		t.Fatalf("dispatched %d, backlogs a=%d b=%d", n, s.Backlog("a"), s.Backlog("b"))
	}
}

// The fairness scenario: two tenants weighted 3:1 under saturation.
func TestThreeToOneShare(t *testing.T) {
	s := New(1)
	_ = s.SetWeight("tenantA/q", 3)
	_ = s.SetWeight("tenantB/q", 1)
	s.Push("tenantA/q", 1_000_000)
	s.Push("tenantB/q", 1_000_000)
	counts := map[string]int{}
	const n = 10_000
	for range n {
		f, _ := s.Next(nil)
		counts[f]++
	}
	share := float64(counts["tenantA/q"]) / n
	if math.Abs(share-0.75) > 0.001 {
		t.Fatalf("tenant A share = %.4f, want 0.75 ± 0.001 (counts %v)", share, counts)
	}
}

func TestVetoSkipsWithoutStarving(t *testing.T) {
	s := New(1)
	s.Push("paused", 10)
	s.Push("ok", 10)
	for range 10 {
		f, ok := s.Next(func(n string) bool { return n != "paused" })
		if !ok || f != "ok" {
			t.Fatalf("got %q,%v; want ok", f, ok)
		}
	}
	if _, ok := s.Next(func(n string) bool { return n != "paused" }); ok {
		t.Fatal("only a vetoed flow remains; Next must return !ok")
	}
	if s.Backlog("paused") != 10 {
		t.Fatal("vetoed flow lost jobs")
	}
}

// Property (architecture §13 "DRR shares converge to weights"): with every flow
// permanently backlogged, after N picks each flow's count is within one round
// of credit (Σweights × quantum) of its ideal N·w/W. That bound is the stated
// tolerance; it is what DRR guarantees, not an empirical fudge factor.
func TestSharesConverge(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		k := rapid.IntRange(2, 6).Draw(t, "flows")
		q := rapid.IntRange(1, 4).Draw(t, "quantum")
		s := New(q)
		weights := make([]int, k)
		total := 0
		for i := range weights {
			weights[i] = rapid.IntRange(1, 100).Draw(t, fmt.Sprintf("w%d", i))
			total += weights[i]
			name := fmt.Sprintf("f%d", i)
			_ = s.SetWeight(name, weights[i])
			s.Push(name, 1<<40)
		}
		n := rapid.IntRange(total*q, 20*total*q).Draw(t, "n")
		counts := make(map[string]int)
		for range n {
			f, _ := s.Next(nil)
			counts[f]++
		}
		bound := float64(total * q)
		for i, w := range weights {
			ideal := float64(n) * float64(w) / float64(total)
			got := float64(counts[fmt.Sprintf("f%d", i)])
			if math.Abs(got-ideal) > bound {
				t.Fatalf("flow %d (w=%d): got %v, ideal %.1f, bound %v", i, w, got, ideal, bound)
			}
		}
	})
}

func TestTokenBucket(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := NewTokenBucket(10, 2, now)
	// Each Allow call consumes a token, so the three calls are not redundant.
	first, second, third := b.Allow(now), b.Allow(now), b.Allow(now)
	if !first || !second || third {
		t.Fatal("burst of 2 not honoured")
	}
	if !b.Allow(now.Add(100 * time.Millisecond)) {
		t.Fatal("token not refilled after 100 ms at 10/s")
	}
	if b.Allow(now.Add(100 * time.Millisecond)) {
		t.Fatal("refilled more than earned")
	}
}
