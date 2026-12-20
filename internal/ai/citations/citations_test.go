package citations

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestValidateTable(t *testing.T) {
	seen := Seen{}
	seen.Add("job", "0193-aaaa")
	seen.Add("doc", "chunk-17")
	md := "Deadlock [[job:0193-aaaa]] see [[doc:chunk-17]] and [[doc:chunk-99]] and [[admin:root]] and [[job:]] and [[ JOB : 0193-aaaa ]]."
	r := Validate(md, seen)
	if r.Removed != 3 {
		t.Errorf("removed = %d, want 3 (unknown id, unknown type, empty id)", r.Removed)
	}
	if len(r.Kept) != 2 {
		t.Errorf("kept = %v, want 2 distinct", r.Kept)
	}
	if strings.Contains(r.Markdown, "chunk-99") || strings.Contains(r.Markdown, "admin") {
		t.Errorf("invalid citation survived: %s", r.Markdown)
	}
	if strings.Count(r.Markdown, RemovedMarker) != 3 {
		t.Errorf("removal not visible: %s", r.Markdown)
	}
}

// Property (PROMPT Phase 9): generate answers mixing valid and invalid IDs and
// assert that exactly the valid ones survive.
func TestExactlyValidSurvive(t *testing.T) {
	types := []string{"job", "run", "doc", "note", "pevent", "user", "admin"}
	rapid.Check(t, func(t *rapid.T) {
		seen := Seen{}
		var pool []Ref
		for i := range rapid.IntRange(0, 10).Draw(t, "seen") {
			r := Ref{types[rapid.IntRange(0, 4).Draw(t, fmt.Sprintf("st%d", i))], rapid.StringMatching(`[a-z0-9-]{1,12}`).Draw(t, fmt.Sprintf("sid%d", i))}
			seen[r] = true
			pool = append(pool, r)
		}
		var b strings.Builder
		wantValid, wantInvalid := 0, 0
		for i := range rapid.IntRange(0, 30).Draw(t, "cites") {
			b.WriteString(rapid.StringMatching(`[a-zA-Z .,]{0,20}`).Draw(t, fmt.Sprintf("text%d", i)))
			if len(pool) > 0 && rapid.Bool().Draw(t, fmt.Sprintf("valid%d", i)) {
				r := pool[rapid.IntRange(0, len(pool)-1).Draw(t, fmt.Sprintf("pick%d", i))]
				fmt.Fprintf(&b, "[[%s:%s]]", r.Type, r.ID)
				wantValid++
			} else {
				r := Ref{types[rapid.IntRange(0, len(types)-1).Draw(t, fmt.Sprintf("it%d", i))], rapid.StringMatching(`[a-z0-9-]{0,12}`).Draw(t, fmt.Sprintf("iid%d", i))}
				if seen[r] {
					wantValid++
				} else {
					wantInvalid++
				}
				fmt.Fprintf(&b, "[[%s:%s]]", r.Type, r.ID)
			}
		}
		res := Validate(b.String(), seen)
		if res.Removed != wantInvalid {
			t.Fatalf("removed %d, want %d", res.Removed, wantInvalid)
		}
		if got := len(marker.FindAllString(res.Markdown, -1)); got != wantValid {
			t.Fatalf("%d citations left, want %d", got, wantValid)
		}
		for _, m := range marker.FindAllStringSubmatch(res.Markdown, -1) {
			if !seen[Ref{m[1], m[2]}] {
				t.Fatalf("unseen citation survived: %s", m[0])
			}
		}
	})
}
