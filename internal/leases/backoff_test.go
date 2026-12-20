package leases

import (
	"math/rand/v2"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func TestBackoffBounds(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		base := time.Duration(rapid.IntRange(1, 5000).Draw(t, "baseMs")) * time.Millisecond
		maxD := base * time.Duration(rapid.IntRange(1, 1000).Draw(t, "mult"))
		n := rapid.IntRange(1, 80).Draw(t, "n")
		r := rand.New(rand.NewPCG(rapid.Uint64().Draw(t, "s1"), 0))
		d := Backoff(n, base, maxD, r)
		ceiling := maxD
		if n < 30 { // base <= 5s, so base<<29 still fits in int64
			ceiling = min(maxD, base<<(n-1))
		}
		if d < 0 || d > ceiling {
			t.Fatalf("Backoff(%d, %v, %v) = %v outside [0, %v]", n, base, maxD, d, ceiling)
		}
	})
}

func TestBackoffSpreads(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	seen := map[time.Duration]bool{}
	for range 100 {
		seen[Backoff(5, time.Second, time.Minute, r)] = true
	}
	if len(seen) < 90 {
		t.Fatalf("only %d distinct delays in 100 draws; jitter is not spreading", len(seen))
	}
	if Backoff(0, time.Second, time.Minute, r) != 0 {
		t.Fatal("no failures means no delay")
	}
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	cases := []struct {
		attempts, max int
		retryable     bool
		deadline      *time.Time
		want          Outcome
	}{
		{1, 5, true, nil, Retry},
		{5, 5, true, nil, Dead},
		{1, 5, false, nil, Dead},
		{1, 5, true, &future, Retry},
		{1, 5, true, &past, Cancel},
		{5, 5, true, &past, Dead}, // exhausted wins: the job really failed
	}
	for i, c := range cases {
		if got := Decide(c.attempts, c.max, c.retryable, c.deadline, now); got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}
