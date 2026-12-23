// Package cron is Kairos's own cron implementation (architecture §6.6): a lexer and
// recursive-descent parser for 5-field expressions and @macros, a typed AST,
// next-fire computation in a time.Location with documented DST semantics, and
// misfire planning. robfig/cron/v3 is imported only by tests, as an oracle.
package cron

import (
	"fmt"
	"strings"
)

type tokKind int

const (
	tNumber tokKind = iota
	tName           // MON, JAN, ...
	tStar           // * (or ? in day fields)
	tComma
	tDash
	tSlash
	tEOF
)

func (k tokKind) String() string {
	return [...]string{"number", "name", "'*'", "','", "'-'", "'/'", "end of field"}[k]
}

type token struct {
	kind tokKind
	text string
	num  int
	pos  int // byte offset within the field
}

// lex turns one field (e.g. "1-5,*/15") into tokens.
func lex(field string) ([]token, error) {
	var toks []token
	for i := 0; i < len(field); {
		c := field[i]
		switch {
		case c == '*' || c == '?':
			toks = append(toks, token{kind: tStar, text: string(c), pos: i})
			i++
		case c == ',':
			toks = append(toks, token{kind: tComma, text: ",", pos: i})
			i++
		case c == '-':
			toks = append(toks, token{kind: tDash, text: "-", pos: i})
			i++
		case c == '/':
			toks = append(toks, token{kind: tSlash, text: "/", pos: i})
			i++
		case c >= '0' && c <= '9':
			j, n := i, 0
			for j < len(field) && field[j] >= '0' && field[j] <= '9' {
				n = n*10 + int(field[j]-'0')
				if n > 1000 {
					return nil, fmt.Errorf("number too large at position %d", i)
				}
				j++
			}
			toks = append(toks, token{kind: tNumber, text: field[i:j], num: n, pos: i})
			i = j
		case isLetter(c):
			j := i
			for j < len(field) && isLetter(field[j]) {
				j++
			}
			toks = append(toks, token{kind: tName, text: strings.ToUpper(field[i:j]), pos: i})
			i = j
		default:
			return nil, fmt.Errorf("unexpected character %q at position %d", c, i)
		}
	}
	return append(toks, token{kind: tEOF, pos: len(field)}), nil
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
