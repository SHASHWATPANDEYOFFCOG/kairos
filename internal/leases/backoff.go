// Package leases holds the pure parts of job leasing. The fenced SQL (dispatch,
// heartbeat extension, expiry scan) lives in internal/scheduler and internal/jobs.
package leases

import (
	"math/rand/v2"
	"time"
)

// Backoff returns the retry delay before attempt n+1 after n failed attempts,
// using "full jitter": uniform in [0, min(max, base·2^(n-1))]. Full jitter
// spreads a thundering herd of simultaneous failures evenly over the window
// instead of re-synchronising them (architecture §6.5, §8).
func Backoff(failedAttempts int, base, maxDelay time.Duration, r *rand.Rand) time.Duration {
	if failedAttempts < 1 || base <= 0 {
		return 0
	}
	ceiling := base
	for i := 1; i < failedAttempts && ceiling < maxDelay; i++ {
		if ceiling > maxDelay/2 { // doubling would pass the cap (or overflow)
			ceiling = maxDelay
			break
		}
		ceiling *= 2
	}
	ceiling = min(ceiling, maxDelay)
	if ceiling <= 0 {
		return 0
	}
	if r == nil { // global source: safe for concurrent use
		return time.Duration(rand.Int64N(int64(ceiling) + 1))
	}
	return time.Duration(r.Int64N(int64(ceiling) + 1))
}

// Outcome decides what happens to a job whose attempt failed or whose lease expired.
type Outcome int

const (
	Retry  Outcome = iota // back to scheduled with backoff
	Dead                  // attempts exhausted or non-retryable
	Cancel                // deadline passed: never start after it
)

// Decide applies architecture §6.5: a past deadline cancels instead of retrying;
// non-retryable failures and exhausted attempts go dead.
func Decide(attempts, maxAttempts int, retryable bool, deadline *time.Time, nextRunAt time.Time) Outcome {
	switch {
	case !retryable || attempts >= maxAttempts:
		return Dead
	case deadline != nil && !nextRunAt.Before(*deadline):
		return Cancel
	default:
		return Retry
	}
}
