// Package chunk splits markdown into retrieval chunks (architecture §7.2): by heading,
// at most MaxTokens per chunk with Overlap tokens carried between neighbours,
// keeping the heading path ("Postgres deadlocks > Retry policy").
//
// Token counting is an approximation: one token per whitespace-separated
// word. Real model tokenizers produce roughly 1.3 tokens per English word, so
// callers pick MaxTokens with that ratio in mind. The approximation is
// deterministic and dependency-free, which is what the property tests need.
package chunk

import (
	"fmt"
	"strings"
	"unicode"
)

// Chunk is one piece of a document.
type Chunk struct {
	Ordinal     int
	HeadingPath string
	Content     string
	TokenCount  int
}

// Options controls chunk size.
type Options struct {
	MaxTokens int // default 400
	Overlap   int // default 60; must be < MaxTokens
}

func (o Options) withDefaults() (Options, error) {
	if o.MaxTokens == 0 {
		o.MaxTokens = 400
	}
	if o.Overlap == 0 && o.MaxTokens > 60 {
		o.Overlap = 60
	}
	if o.MaxTokens < 1 || o.Overlap < 0 || o.Overlap >= o.MaxTokens {
		return o, fmt.Errorf("chunk: need 0 <= overlap (%d) < max tokens (%d)", o.Overlap, o.MaxTokens)
	}
	return o, nil
}

type section struct {
	path string
	text string
}

// splitSections walks lines, tracking ATX headings (# .. ######) outside code
// fences. Heading lines go into the path, not the content.
func splitSections(doc string) []section {
	var out []section
	var stack []string // stack[i] = heading text at level i+1
	var body strings.Builder
	inFence := false
	flush := func() {
		if strings.TrimSpace(body.String()) != "" {
			out = append(out, section{path: strings.Join(nonEmpty(stack), " > "), text: body.String()})
		}
		body.Reset()
	}
	for line := range strings.SplitAfterSeq(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
		}
		if !inFence {
			if level, title, ok := heading(trimmed); ok {
				flush()
				for len(stack) < level {
					stack = append(stack, "")
				}
				stack = stack[:level]
				stack[level-1] = title
				continue
			}
		}
		body.WriteString(line)
	}
	flush()
	return out
}

func heading(line string) (int, string, bool) {
	level := 0
	for level < len(line) && line[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level >= len(line) || line[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(strings.TrimRight(line[level:], "#")), true
}

func nonEmpty(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// pieces splits text into tokens that each keep their trailing whitespace, so
// concatenating pieces reproduces the text exactly (leading whitespace is
// attached to the first piece).
func pieces(text string) []string {
	var out []string
	start := 0
	i := 0
	for i < len(text) && unicode.IsSpace(rune(text[i])) {
		i++
	}
	for i < len(text) {
		for i < len(text) && !unicode.IsSpace(rune(text[i])) {
			i++
		}
		for i < len(text) && unicode.IsSpace(rune(text[i])) {
			i++
		}
		out = append(out, text[start:i])
		start = i
	}
	return out
}

// Split chunks a markdown document.
func Split(doc string, opt Options) ([]Chunk, error) {
	opt, err := opt.withDefaults()
	if err != nil {
		return nil, err
	}
	var out []Chunk
	step := opt.MaxTokens - opt.Overlap
	for _, sec := range splitSections(doc) {
		ps := pieces(sec.text)
		for start := 0; start < len(ps); start += step {
			end := min(start+opt.MaxTokens, len(ps))
			out = append(out, Chunk{
				Ordinal:     len(out),
				HeadingPath: sec.path,
				Content:     strings.TrimSpace(strings.Join(ps[start:end], "")),
				TokenCount:  end - start,
			})
			if end == len(ps) {
				break
			}
		}
	}
	return out, nil
}

// CountTokens applies the same approximation as Split.
func CountTokens(s string) int { return len(strings.Fields(s)) }
