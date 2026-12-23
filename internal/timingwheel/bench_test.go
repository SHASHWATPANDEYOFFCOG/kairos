package timingwheel

import (
	"container/heap"
	"fmt"
	"testing"
	"time"
)

// architecture §6.3 / §13: wheel vs container/heap at 10k and 100k timers.
// Each iteration inserts n timers spread over the horizon, then expires them all.

type item struct {
	key int
	at  time.Time
}
type minHeap []item

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(item)) }
func (h *minHeap) Pop() any {
	old := *h
	it := old[len(old)-1]
	*h = old[:len(old)-1]
	return it
}

func BenchmarkWheel(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := New[int](100*time.Millisecond, 600, t0)
				for i := range n {
					w.Add(i, t0.Add(time.Duration(i%60000)*time.Millisecond))
				}
				for tick := 1; tick <= 600; tick++ {
					w.Advance(t0.Add(time.Duration(tick) * 100 * time.Millisecond))
				}
			}
		})
	}
}

func BenchmarkHeap(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				h := &minHeap{}
				for i := range n {
					heap.Push(h, item{i, t0.Add(time.Duration(i%60000) * time.Millisecond)})
				}
				for tick := 1; tick <= 600; tick++ {
					now := t0.Add(time.Duration(tick) * 100 * time.Millisecond)
					for h.Len() > 0 && !(*h)[0].at.After(now) {
						heap.Pop(h)
					}
				}
			}
		})
	}
}
