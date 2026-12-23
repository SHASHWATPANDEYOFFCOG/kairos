package fairsched

import "time"

// TokenBucket is a per-node rate limiter. architecture §6.4 sizes each node's bucket at
// rate × owned_partitions / 64, so the cluster-wide limit is approximate: if
// ready jobs are unevenly spread across partitions, a node can be idle while
// another is throttled, so the effective global rate can fall below the limit,
// and during an ownership move two nodes can briefly both count a partition
// (overshoot ≤ rate × lease TTL / 64 per moved partition).
type TokenBucket struct {
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
}

// NewTokenBucket starts full.
func NewTokenBucket(ratePerSec, burst float64, now time.Time) *TokenBucket {
	return &TokenBucket{rate: ratePerSec, burst: burst, tokens: burst, last: now}
}

// SetRate changes the rate (e.g. when owned partitions change), keeping tokens.
func (b *TokenBucket) SetRate(ratePerSec, burst float64) {
	b.rate, b.burst = ratePerSec, burst
	b.tokens = min(b.tokens, burst)
}

// Allow takes one token if available.
func (b *TokenBucket) Allow(now time.Time) bool {
	if dt := now.Sub(b.last).Seconds(); dt > 0 {
		b.tokens = min(b.burst, b.tokens+dt*b.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}
