package triage

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/llm"
)

// LocalResponder answers triage requests offline. It reads the same prompt a
// hosted model would, ranks the evidence with fixed rules and answers through
// the same submit_triage tool, citing only refs present in the prompt.
func LocalResponder(req llm.Request) (llm.Response, error) {
	var prompt string
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if m.Role == "user" && b.Type == "text" {
				prompt += b.Text
			}
		}
	}
	p := parsePrompt(prompt)
	ans := localAnswer(p)
	input, _ := json.Marshal(ans)
	return llm.Response{Content: []llm.Block{{Type: "tool_use", ID: "local_1", Name: Tool.Name, Input: input}}}, nil
}

type element struct {
	tag   string
	attrs map[string]string
	body  string
}

type parsed struct {
	job      element
	errText  string
	similar  []element
	notes    []element
	evidence []element
}

var (
	elemRe = regexp.MustCompile(`(?s)<(job|similar_failure|note|evidence)((?:\s+[a-z_]+="[^"]*")*)\s*(/>|>(.*?)</(?:similar_failure|note|evidence)>)`)
	attrRe = regexp.MustCompile(`([a-z_]+)="([^"]*)"`)
	errRe  = regexp.MustCompile(`(?s)<error>\n?(.*?)\n?</error>`)
)

func parsePrompt(s string) parsed {
	var p parsed
	if m := errRe.FindStringSubmatch(s); m != nil {
		p.errText = strings.TrimSpace(m[1])
	}
	for _, m := range elemRe.FindAllStringSubmatch(s, -1) {
		e := element{tag: m[1], attrs: map[string]string{}, body: strings.TrimSpace(m[4])}
		for _, a := range attrRe.FindAllStringSubmatch(m[2], -1) {
			e.attrs[a[1]] = html.UnescapeString(a[2])
		}
		switch e.tag {
		case "job":
			p.job = e
		case "similar_failure":
			p.similar = append(p.similar, e)
		case "note":
			p.notes = append(p.notes, e)
		case "evidence":
			p.evidence = append(p.evidence, e)
		}
	}
	return p
}

func num(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }

// cue maps error text to a generic diagnosis when no evidence explains it.
var cues = []struct {
	words []string
	cause string
}{
	{[]string{" 550 ", " 553 ", "recipient address rejected", "mailbox unavailable", "no such user", "declined", "insufficient_funds", "404 not found", "422 ", "does not exist"}, "The dependency answered and refused this specific request: the input itself (a recipient, a card, a record id) is no longer valid, so every retry gets the same answer. Correct or drop the input instead of replaying the job as is."},
	{[]string{"timeout", "timed out", "deadline exceeded"}, "The handler ran past its timeout on every attempt. Either the work is too slow for the configured timeout or a dependency is hanging; check the dependency's latency before raising the timeout."},
	{[]string{"connection refused", "connection reset", "no such host", "eof", "service unavailable", "temporarily unavailable", "502", "503", "504"}, "A downstream dependency was unreachable or overloaded for the whole retry window. Replay once it is healthy; retrying sooner will fail the same way."},
	{[]string{"401", "403", "unauthorized", "forbidden", "permission denied", "invalid token"}, "The handler's credentials were rejected. Rotate or fix the credential; replaying without that will fail again."},
	{[]string{"429", "rate limit", "too many requests"}, "The handler was rate limited by a dependency. Lower the queue's concurrency or add a rate limit, then replay."},
	{[]string{"invalid", "parse", "unmarshal", "decode", "schema", "missing field", "no entry for key", "undefined", "null", "nil pointer", "panic"}, "The failure is deterministic: every attempt hit the same error on the same input. This looks like a poison message or a handler bug, so retries cannot help; fix the handler or the payload before replaying."},
}

func localAnswer(p parsed) Answer {
	jobRef := p.job.attrs["ref"]
	kind, queue := p.job.attrs["kind"], p.job.attrs["queue"]
	attempts, maxAttempts := p.job.attrs["attempts"], p.job.attrs["max_attempts"]
	sig := firstLine(p.errText)
	if sig == "" {
		sig = "no error message"
	}
	a := Answer{Confidence: "low"}
	if maxAttempts == "" || attempts == maxAttempts {
		a.Summary = fmt.Sprintf("%s on queue %s used all %s attempts; the final error was %q [[%s]].", kind, queue, attempts, sig, jobRef)
	} else {
		a.Summary = fmt.Sprintf("%s on queue %s failed permanently on attempt %s of %s with %q [[%s]].", kind, queue, attempts, maxAttempts, sig, jobRef)
	}

	// Best supporting evidence, strongest first: a matching incident note, a
	// near-identical past failure, then the best runbook section.
	var parts []string
	if len(p.notes) > 0 {
		n := p.notes[0]
		res := ""
		if _, r, ok := strings.Cut(n.body, "Resolution:"); ok {
			res = strings.TrimSpace(r)
		}
		if res != "" {
			parts = append(parts, fmt.Sprintf("An incident note for this failure, %q, recorded the fix: %s [[%s]].", n.attrs["title"], trimSentence(res), n.attrs["ref"]))
		} else {
			parts = append(parts, fmt.Sprintf("An incident note describes this failure: %q [[%s]].", n.attrs["title"], n.attrs["ref"]))
		}
		a.Confidence = "high"
	}
	for _, s := range p.similar {
		if num(s.attrs["similarity"]) >= 0.85 {
			parts = append(parts, fmt.Sprintf("The same error appeared before in %s on %s (%s occurrences) [[%s]].",
				s.attrs["kind"], s.attrs["queue"], s.attrs["occurrences"], s.attrs["ref"]))
			if a.Confidence == "low" {
				a.Confidence = "medium"
			}
			break
		}
	}
	if e, ok := relevantEvidence(p.errText, p.evidence); ok {
		strong := e.attrs["vector_rank"] != "0" && e.attrs["text_rank"] != "0"
		section := e.attrs["section"]
		if section == "" {
			section = e.attrs["title"]
		}
		parts = append(parts, fmt.Sprintf("The runbook %q covers this (%s): %s [[%s]].", e.attrs["title"], section, trimSentence(firstSentence(e.body)), e.attrs["ref"]))
		if strong && a.Confidence == "low" {
			a.Confidence = "medium"
		}
	}
	lower := strings.ToLower(p.errText)
	for _, c := range cues {
		if containsAny(lower, c.words) {
			parts = append([]string{c.cause}, parts...)
			break
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "The evidence available does not explain this failure. Inspect the handler logs for these attempts.")
	}
	a.SuspectedCause = strings.Join(parts, " ")
	return a
}

// relevantEvidence returns the highest-ranked evidence chunk that shares at
// least two meaningful words with the error, so a runbook is cited only when
// it is plausibly about this failure.
func relevantEvidence(errText string, ev []element) (element, bool) {
	words := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(errText), -1) {
		if len(w) >= 4 && !commonWords[w] {
			words[w] = true
		}
	}
	for _, e := range ev {
		seen := map[string]bool{}
		for _, w := range wordRe.FindAllString(strings.ToLower(e.attrs["title"]+" "+e.body), -1) {
			if words[w] {
				seen[w] = true
			}
		}
		if len(seen) >= 2 {
			return e, true
		}
	}
	return element{}, false
}

var (
	wordRe      = regexp.MustCompile(`[a-z][a-z_]+`)
	commonWords = map[string]bool{"error": true, "failed": true, "with": true, "from": true, "that": true, "this": true,
		"when": true, "address": true, "executing": true, "returned": true, "request": true}
)

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// firstSentence skips headings and list markers and returns the first sentence.
func firstSentence(body string) string {
	for line := range strings.Lines(body) {
		l := strings.TrimSpace(line)
		l = strings.TrimLeft(l, "#-*0123456789. ")
		if len(l) < 20 {
			continue
		}
		if i := strings.Index(l, ". "); i > 0 {
			return l[:i+1]
		}
		return l
	}
	return strings.TrimSpace(body)
}

func trimSentence(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 280 {
		s = s[:280] + "…"
	}
	return strings.TrimRight(s, ".")
}
