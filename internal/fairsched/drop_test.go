package fairsched

import "testing"

func TestDropRemovesFlowAndPushReactivates(t *testing.T) {
	s := New(1)
	_ = s.SetWeight("a", 1)
	_ = s.SetWeight("b", 1)
	s.Push("a", 5)
	s.Push("b", 5)
	s.Drop("a")
	if s.Backlog("a") != 0 {
		t.Fatalf("backlog after drop = %d", s.Backlog("a"))
	}
	for i := 0; i < 5; i++ {
		if n, ok := s.Next(nil); !ok || n != "b" {
			t.Fatalf("pick %d = %q %v, want b", i, n, ok)
		}
	}
	if _, ok := s.Next(nil); ok {
		t.Fatal("expected no flows left")
	}
	s.Drop("missing") // no-op
	s.Push("a", 1)
	if n, ok := s.Next(nil); !ok || n != "a" {
		t.Fatalf("after re-push got %q %v", n, ok)
	}
}
