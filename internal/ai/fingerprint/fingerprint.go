// Package fingerprint normalises job errors into signatures and hashes them
// (architecture §7.5), so identical failures group together for free and only
// genuinely new failures cost an LLM call.
package fingerprint

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// Order matters: specific patterns run before general ones (a timestamp
// contains numbers; a UUID contains hex).
var rules = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`\d{4}-\d{2}-\d{2}[t ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:z|[+-]\d{2}:?\d{2})?`), "<ts>"},
	{regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "<uuid>"},
	// One bounced mailbox per message must not mean one group per recipient.
	{regexp.MustCompile(`[a-z0-9._%+-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}`), "<email>"},
	// Keep scheme and host (they identify *which* dependency failed); drop the path.
	{regexp.MustCompile(`([a-z][a-z0-9+.-]*://[^/\s"']+)/[^\s"']*`), "$1/<path>"},
	{regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`), "<ip>"},
	{regexp.MustCompile(`"[^"]*"|'[^']*'`), "<str>"},
	// Pure digit runs become <n> before the hex rule, so 1234567 and 12345678
	// normalise the same way. \b keeps digits inside hex tokens intact.
	{regexp.MustCompile(`\b\d+(?:\.\d+)?\b`), "<n>"},
	{regexp.MustCompile(`\b(?:0x)?[0-9a-f]{8,}\b`), "<hex>"},
	// Prefixed object ids (cus_0042, ch_3Nf8x2, inv_9a1b) carry a digit; plain
	// snake_case words such as card_declined do not and survive.
	{regexp.MustCompile(`\b[a-z]{2,10}_[a-z0-9]*\d[a-z0-9]*\b`), "<id>"},
	{regexp.MustCompile(`\s+`), " "},
}

// Normalize returns the signature of an error message: its first line,
// lowercased, with volatile values replaced by placeholders.
func Normalize(errMsg string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(errMsg), "\n")
	s := strings.ToLower(first)
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return strings.TrimSpace(s)
}

// Of returns sha256(kind + "\n" + signature) as hex.
func Of(kind, signature string) string {
	sum := sha256.Sum256([]byte(kind + "\n" + signature))
	return hex.EncodeToString(sum[:])
}
