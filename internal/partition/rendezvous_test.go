package partition

import (
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func nodes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("node-%d", i+1)
	}
	return out
}

func TestOwnerEmpty(t *testing.T) {
	if got := Owner(3, nil); got != "" {
		t.Fatalf("Owner with no live nodes = %q, want empty", got)
	}
}

func TestOwnerOrderIndependent(t *testing.T) {
	a := []string{"a", "b", "c", "d"}
	b := []string{"d", "c", "b", "a"}
	for p := range NumPartitions {
		if Owner(p, a) != Owner(p, b) {
			t.Fatalf("partition %d: owner depends on slice order", p)
		}
	}
}

func TestDesiredCoversAll(t *testing.T) {
	live := nodes(3)
	seen := map[int]bool{}
	for _, n := range live {
		for _, p := range Desired(n, live) {
			if seen[p] {
				t.Fatalf("partition %d desired by two nodes", p)
			}
			seen[p] = true
		}
	}
	if len(seen) != NumPartitions {
		t.Fatalf("covered %d partitions, want %d", len(seen), NumPartitions)
	}
}

// Property (architecture §13): removing one node moves only that node's partitions,
// and adding one node moves partitions only *to* the new node.
func TestMinimalMovement(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(2, 12).Draw(t, "n")
		live := nodes(n)
		before := Assign(live)

		victim := rapid.IntRange(0, n-1).Draw(t, "victim")
		after := Assign(append(append([]string{}, live[:victim]...), live[victim+1:]...))
		for p := range NumPartitions {
			if before[p] != live[victim] && after[p] != before[p] {
				t.Fatalf("removing %s moved partition %d from %s to %s", live[victim], p, before[p], after[p])
			}
		}

		added := Assign(append(append([]string{}, live...), "node-new"))
		for p := range NumPartitions {
			if added[p] != before[p] && added[p] != "node-new" {
				t.Fatalf("adding a node moved partition %d between existing nodes", p)
			}
		}
	})
}

// Balance: with 3 nodes over 64 partitions, each node should own roughly a third.
// Tolerance is loose (8..36) because 64 draws is a small sample; the point is to
// catch a broken hash (e.g. one node owning everything), not to measure uniformity.
func TestBalanceRough(t *testing.T) {
	for n := 2; n <= 5; n++ {
		live := nodes(n)
		counts := map[string]int{}
		for _, o := range Assign(live) {
			counts[o]++
		}
		for _, node := range live {
			if c := counts[node]; c < NumPartitions/n/2 || c > NumPartitions*2/n {
				t.Fatalf("%d nodes: %s owns %d partitions (counts %v)", n, node, c, counts)
			}
		}
	}
}

func TestSafetyDeadline(t *testing.T) {
	renew := time.Now()
	ttl, margin := 10*time.Second, 2*time.Second
	if !StillValid(renew.Add(7999*time.Millisecond), renew, ttl, margin) {
		t.Fatal("lease should be valid just before renew+8s")
	}
	if StillValid(renew.Add(8*time.Second), renew, ttl, margin) {
		t.Fatal("lease must be invalid at renew+8s (TTL 10s − margin 2s)")
	}
}
