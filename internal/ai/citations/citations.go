// Package citations enforces "grounded or silent" (architecture §7.1, §7.7): the model
// may cite only objects that a tool actually returned during this answer.
package citations

import (
	"regexp"
	"strings"
)

// Types the model may cite.
var Types = map[string]bool{"job": true, "run": true, "doc": true, "note": true, "pevent": true}

// RemovedMarker replaces each stripped citation, so the reader sees that an
// unverified reference was removed rather than silently losing it.
const RemovedMarker = "[unverified reference removed]"

// marker matches anything shaped like [[type:id]], including unknown types
// and junk IDs, so nothing citation-like escapes validation.
var marker = regexp.MustCompile(`\[\[\s*([A-Za-z_]+)\s*:\s*([^\]]*?)\s*\]\]`)

// Ref is one verified citation.
type Ref struct {
	Type string
	ID   string
}

// Seen is the set of objects tools returned during the current answer.
type Seen map[Ref]bool

// Add records a tool-returned object.
func (s Seen) Add(typ, id string) { s[Ref{typ, id}] = true }

// Result of validation.
type Result struct {
	Markdown string
	Kept     []Ref // distinct, in first-appearance order
	Removed  int
}

// Validate keeps a citation only if its exact (type, id) is in seen.
func Validate(markdown string, seen Seen) Result {
	var res Result
	kept := map[Ref]bool{}
	res.Markdown = marker.ReplaceAllStringFunc(markdown, func(m string) string {
		sub := marker.FindStringSubmatch(m)
		ref := Ref{strings.ToLower(sub[1]), sub[2]}
		if !Types[ref.Type] || ref.ID == "" || !seen[ref] {
			res.Removed++
			return RemovedMarker
		}
		if !kept[ref] {
			kept[ref] = true
			res.Kept = append(res.Kept, ref)
		}
		return "[[" + ref.Type + ":" + ref.ID + "]]"
	})
	return res
}
