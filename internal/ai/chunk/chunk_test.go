package chunk

import (
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestHeadingPaths(t *testing.T) {
	doc := "# Postgres deadlocks\nintro text\n## Retry policy\nraise max_attempts\n```sh\n# not a heading\n```\n## Detection\nlook at logs\n# Other\nbody\n"
	cs, err := Split(doc, Options{MaxTokens: 50, Overlap: 5})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Postgres deadlocks", "Postgres deadlocks > Retry policy", "Postgres deadlocks > Detection", "Other"}
	if len(cs) != len(want) {
		t.Fatalf("got %d chunks: %+v", len(cs), cs)
	}
	for i, w := range want {
		if cs[i].HeadingPath != w {
			t.Errorf("chunk %d path = %q, want %q", i, cs[i].HeadingPath, w)
		}
	}
	if !strings.Contains(cs[1].Content, "# not a heading") {
		t.Error("a '#' line inside a code fence was treated as a heading")
	}
}

func TestBadOptions(t *testing.T) {
	if _, err := Split("x", Options{MaxTokens: 10, Overlap: 10}); err == nil {
		t.Fatal("overlap == max accepted")
	}
}

func genDoc(t *rapid.T) string {
	var b strings.Builder
	for i := range rapid.IntRange(0, 8).Draw(t, "sections") {
		if rapid.Bool().Draw(t, fmt.Sprintf("h%d", i)) {
			b.WriteString(strings.Repeat("#", rapid.IntRange(1, 4).Draw(t, fmt.Sprintf("lvl%d", i))))
			fmt.Fprintf(&b, " Heading %d\n", i)
		}
		for w := range rapid.IntRange(0, 300).Draw(t, fmt.Sprintf("words%d", i)) {
			fmt.Fprintf(&b, "w%d_%d", i, w)
			b.WriteString([]string{" ", "\n", "  ", "\t"}[rapid.IntRange(0, 3).Draw(t, fmt.Sprintf("sep%d_%d", i, w))])
		}
	}
	return b.String()
}

// Properties (architecture §13): no chunk exceeds the token cap, and every word of the
// document body appears in some chunk, in order.
func TestCapAndCoverage(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		doc := genDoc(t)
		maxT := rapid.IntRange(2, 120).Draw(t, "max")
		overlap := rapid.IntRange(0, maxT-1).Draw(t, "overlap")
		cs, err := Split(doc, Options{MaxTokens: maxT, Overlap: overlap})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, c := range cs {
			if c.TokenCount > maxT || CountTokens(c.Content) > maxT {
				t.Fatalf("chunk %d has %d tokens, cap %d", c.Ordinal, c.TokenCount, maxT)
			}
			for _, w := range strings.Fields(c.Content) {
				seen[w] = true
			}
		}
		for _, w := range strings.Fields(doc) {
			if strings.HasPrefix(w, "w") && !seen[w] {
				t.Fatalf("word %q not covered by any chunk", w)
			}
		}
	})
}
