// Package redact removes secrets and personal data before any text leaves for
// an external LLM provider (SPEC §7.9 step 3), and filters job payloads down
// to the tenant's allow-listed fields.
package redact

import (
	"regexp"
	"strings"
)

type rule struct {
	name string
	re   *regexp.Regexp
}

var rules = []rule{
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\b`)},
	{"anthropic_or_openai_key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`)},
	{"aws_access_key", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"bearer", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{8,}=*`)},
	{"kairos_key", regexp.MustCompile(`\bkr_(?:live|wkr)_[A-Za-z0-9_]{6,}`)},
	// key=value secrets in URLs, DSNs, logs: password=..., api_key: ..., token=...
	{"secret_kv", regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|api[_-]?key|token|access[_-]?token)(["']?\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s&,;"']+)`)},
	// DSN user-info: postgres://user:pass@host
	{"url_userinfo", regexp.MustCompile(`([a-z][a-z0-9+.-]*://[^/\s:@]+):[^/\s@]+@`)},
	{"email", regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)},
}

// Candidate card numbers: 13-19 digits, optionally separated by single spaces
// or dashes. Only Luhn-valid candidates are redacted, to spare order IDs.
var cardCandidate = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)

// Text redacts s and returns the result plus the number of redactions.
func Text(s string) (string, int) {
	n := 0
	for _, r := range rules {
		s = r.re.ReplaceAllStringFunc(s, func(m string) string {
			n++
			switch r.name {
			case "secret_kv":
				sub := r.re.FindStringSubmatch(m)
				return sub[1] + sub[2] + "[REDACTED]"
			case "url_userinfo":
				sub := r.re.FindStringSubmatch(m)
				return sub[1] + ":[REDACTED]@"
			}
			return "[REDACTED:" + r.name + "]"
		})
	}
	// Card candidates inside UUIDs (whose groups can be all digits) are ids,
	// not card numbers: redacting them would break citations.
	ids := uuidPattern.FindAllStringIndex(s, -1)
	var b strings.Builder
	last := 0
	for _, loc := range cardCandidate.FindAllStringIndex(s, -1) {
		digits := strings.NewReplacer(" ", "", "-", "").Replace(s[loc[0]:loc[1]])
		if !luhn(digits) || overlaps(loc, ids) {
			continue
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString("[REDACTED:card]")
		last = loc[1]
		n++
	}
	b.WriteString(s[last:])
	return b.String(), n
}

var uuidPattern = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)

func overlaps(loc []int, spans [][]int) bool {
	for _, sp := range spans {
		if loc[0] < sp[1] && sp[0] < loc[1] {
			return true
		}
	}
	return false
}

func luhn(d string) bool {
	if len(d) < 13 || len(d) > 19 {
		return false
	}
	sum, double := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		x := int(d[i] - '0')
		if double {
			x *= 2
			if x > 9 {
				x -= 9
			}
		}
		sum += x
		double = !double
	}
	return sum%10 == 0
}

// Payload keeps only allow-listed fields (tenant_ai_settings.send_payload_fields).
// Dotted entries ("customer.country") select nested fields. A sensitive job
// contributes nothing. String values that survive are still passed through Text.
func Payload(p map[string]any, allow []string, sensitive bool) map[string]any {
	out := map[string]any{}
	if sensitive || len(allow) == 0 {
		return out
	}
	for _, path := range allow {
		parts := strings.Split(path, ".")
		v, ok := get(p, parts)
		if !ok {
			continue
		}
		set(out, parts, scrub(v))
	}
	return out
}

func get(m map[string]any, parts []string) (any, bool) {
	var cur any = m
	for _, p := range parts {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = mm[p]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func set(m map[string]any, parts []string, v any) {
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

func scrub(v any) any {
	switch x := v.(type) {
	case string:
		s, _ := Text(x)
		return s
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[k] = scrub(vv)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, vv := range x {
			out[i] = scrub(vv)
		}
		return out
	}
	return v
}
