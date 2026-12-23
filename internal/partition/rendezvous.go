// Package partition holds the pure parts of partition ownership: which live
// node *should* own each partition (rendezvous hashing) and the local lease
// safety deadline. The database lease and fencing code lives in internal/scheduler.
package partition

import (
	"encoding/binary"
	"hash/fnv"
	"time"
)

// NumPartitions is fixed by architecture §6.1 and the partitions.id CHECK constraint.
const NumPartitions = 64

// score is the rendezvous ("highest random weight") hash of (node, partition).
// FNV-1a is stable across processes and Go versions, which matters because
// every node must compute the same answer independently.
func score(node string, p int) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(node))
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], uint16(p))
	_, _ = h.Write(b[:])
	// FNV's low bits are weakly mixed for short inputs; finish with a
	// splitmix64 step so scores are well distributed.
	x := h.Sum64()
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}

// Owner returns the live node with the highest score for partition p, or ""
// when there are no live nodes. Ties (astronomically unlikely) break by name
// so the result is deterministic.
func Owner(p int, live []string) string {
	best, bestScore := "", uint64(0)
	for _, n := range live {
		s := score(n, p)
		if best == "" || s > bestScore || (s == bestScore && n < best) {
			best, bestScore = n, s
		}
	}
	return best
}

// Assign maps every partition to its desired owner.
func Assign(live []string) [NumPartitions]string {
	var out [NumPartitions]string
	for p := range NumPartitions {
		out[p] = Owner(p, live)
	}
	return out
}

// Desired returns the partitions node `me` should own given the live set.
func Desired(me string, live []string) []int {
	var ps []int
	for p := range NumPartitions {
		if Owner(p, live) == me {
			ps = append(ps, p)
		}
	}
	return ps
}

// SafetyDeadline is the instant after which a node must stop acting on a
// partition, measured locally. lastRenew must come from time.Now() so it
// carries Go's monotonic clock reading: comparisons against it are immune to
// wall-clock jumps (NTP steps, manual changes). architecture §6.1: renew + TTL − margin.
func SafetyDeadline(lastRenew time.Time, ttl, margin time.Duration) time.Time {
	return lastRenew.Add(ttl - margin)
}

// StillValid reports whether a lease renewed at lastRenew may still be acted on.
func StillValid(now, lastRenew time.Time, ttl, margin time.Duration) bool {
	return now.Before(SafetyDeadline(lastRenew, ttl, margin))
}
