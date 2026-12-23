package llm

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

// Local is the deterministic, in-process provider. It never leaves the
// deployment, so tenants can use AI features with external providers off.
// Each feature registers a Responder that produces an extractive answer from
// the evidence in the request; output is a pure function of the input, which
// keeps CI, demos and the eval suite reproducible offline.
type Local struct {
	Responders map[string]Responder
}

// Responder answers one feature's requests.
type Responder func(req Request) (Response, error)

func (l *Local) Name() string        { return "local" }
func (l *Local) External() bool      { return false }
func (l *Local) Model(_ Tier) string { return "kairos-local-1" }

func (l *Local) Complete(_ context.Context, model string, req Request) (Response, error) {
	r, ok := l.Responders[req.Feature]
	if !ok {
		return Response{}, fmt.Errorf("local provider: no responder for feature %q", req.Feature)
	}
	resp, err := r(req)
	if err != nil {
		return Response{}, err
	}
	resp.Model = model
	if resp.StopReason == "" {
		resp.StopReason = "end_turn"
		if len(resp.ToolUses()) > 0 {
			resp.StopReason = "tool_use"
		}
	}
	// Approximate token accounting so budgets and usage behave realistically.
	resp.Usage = Usage{In: approxTokens(req), Out: int64(len(strings.Fields(resp.TextOut())) + 8*len(resp.ToolUses()))}
	return resp, nil
}

func approxTokens(req Request) int64 {
	n := len(strings.Fields(req.System))
	for _, m := range req.Messages {
		for _, b := range m.Content {
			n += len(strings.Fields(b.Text)) + len(strings.Fields(b.Content)) + len(b.Input)/6
		}
	}
	return int64(n*4/3 + 1)
}

// HashEmbedder embeds text by feature hashing (the "hashing trick") of
// normalised word unigrams and bigrams into Dim signed buckets, then
// L2-normalises. Lexical overlap therefore yields real cosine similarity, so
// retrieval works offline and deterministically. It is not semantic: synonyms
// without shared stems do not match. A real embedding model replaces it by
// configuration (VOYAGE_API_KEY).
type HashEmbedder struct{ D int }

func (h HashEmbedder) Model() string { return fmt.Sprintf("kairos-hash-%d", h.Dim()) }
func (h HashEmbedder) Dim() int {
	if h.D == 0 {
		return 1024
	}
	return h.D
}

func (h HashEmbedder) Embed(_ context.Context, texts []string, _ bool) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = h.vector(t)
	}
	return out, nil
}

var stop = map[string]bool{
	"the": true, "a": true, "an": true, "and": true, "or": true, "of": true, "to": true, "in": true, "on": true,
	"for": true, "is": true, "are": true, "was": true, "be": true, "it": true, "this": true, "that": true, "with": true,
	"as": true, "at": true, "by": true, "from": true, "if": true, "not": true, "no": true, "so": true, "do": true,
	"does": true, "why": true, "what": true, "how": true, "my": true, "we": true, "our": true, "i": true, "you": true,
	"can": true, "when": true, "which": true, "then": true, "than": true, "into": true, "its": true, "has": true, "have": true,
}

// Tokens normalises text into stemmed, stop-word-free terms.
func Tokens(s string) []string {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	out := fields[:0]
	for _, f := range fields {
		if len(f) < 2 || stop[f] {
			continue
		}
		out = append(out, stem(f))
	}
	return out
}

func stem(w string) string {
	for _, suf := range []string{"ing", "ed", "es", "s"} {
		if len(w) > len(suf)+3 && strings.HasSuffix(w, suf) {
			return w[:len(w)-len(suf)]
		}
	}
	return w
}

func (h HashEmbedder) vector(text string) []float32 {
	d := h.Dim()
	v := make([]float64, d)
	toks := Tokens(text)
	add := func(term string, w float64) {
		f := fnv.New64a()
		_, _ = f.Write([]byte(term))
		x := f.Sum64()
		idx := int(x % uint64(d))
		if (x>>63)&1 == 1 {
			w = -w
		}
		v[idx] += w
	}
	for i, t := range toks {
		add(t, 1)
		if i > 0 {
			add(toks[i-1]+" "+t, 0.5)
		}
	}
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	out := make([]float32, d)
	if norm == 0 {
		return out
	}
	norm = math.Sqrt(norm)
	for i, x := range v {
		out[i] = float32(x / norm)
	}
	return out
}

// Cosine returns the cosine similarity of two unit vectors.
func Cosine(a, b []float32) float64 {
	var s float64
	for i := range a {
		if i < len(b) {
			s += float64(a[i]) * float64(b[i])
		}
	}
	return s
}
