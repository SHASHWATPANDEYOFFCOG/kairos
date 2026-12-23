package dag

// Branch-expression language (architecture §6.7). It has its own lexer and
// recursive-descent parser; nothing is ever passed to eval or a script engine.
//
//	expr       := or
//	or         := and ( '||' and )*
//	and        := primary ( '&&' primary )*
//	primary    := '(' expr ')' | comparison
//	comparison := ref op literal
//	ref        := '$' '.' IDENT '.' 'result' ( '.' IDENT )*
//	op         := '==' | '!=' | '<' | '>' | 'in'
//	literal    := STRING | NUMBER | 'true' | 'false' | 'null' | '[' literal (',' literal)* ']'
//
// Evaluation rules: a missing path is null; '<' and '>' compare numbers only
// and are false otherwise; '==' compares by JSON value; 'in' tests membership
// in a list literal.

import (
	"fmt"
	"strconv"
	"strings"
)

type ekind int

const (
	eEOF ekind = iota
	eDollar
	eDot
	eIdent
	eString
	eNumber
	eLParen
	eRParen
	eLBrack
	eRBrack
	eComma
	eAnd
	eOr
	eOp // == != < >
)

type etok struct {
	kind ekind
	text string
	pos  int
}

func elex(src string) ([]etok, error) {
	var out []etok
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '$':
			out = append(out, etok{eDollar, "$", i})
			i++
		case c == '.':
			out = append(out, etok{eDot, ".", i})
			i++
		case c == '(':
			out = append(out, etok{eLParen, "(", i})
			i++
		case c == ')':
			out = append(out, etok{eRParen, ")", i})
			i++
		case c == '[':
			out = append(out, etok{eLBrack, "[", i})
			i++
		case c == ']':
			out = append(out, etok{eRBrack, "]", i})
			i++
		case c == ',':
			out = append(out, etok{eComma, ",", i})
			i++
		case strings.HasPrefix(src[i:], "&&"):
			out = append(out, etok{eAnd, "&&", i})
			i += 2
		case strings.HasPrefix(src[i:], "||"):
			out = append(out, etok{eOr, "||", i})
			i += 2
		case strings.HasPrefix(src[i:], "=="), strings.HasPrefix(src[i:], "!="):
			out = append(out, etok{eOp, src[i : i+2], i})
			i += 2
		case c == '<' || c == '>':
			out = append(out, etok{eOp, string(c), i})
			i++
		case c == '"':
			j := i + 1
			var sb strings.Builder
			for ; j < len(src) && src[j] != '"'; j++ {
				if src[j] == '\\' && j+1 < len(src) {
					j++
					switch src[j] {
					case '"', '\\':
						sb.WriteByte(src[j])
					case 'n':
						sb.WriteByte('\n')
					default:
						return nil, fmt.Errorf("position %d: unknown escape \\%c", j, src[j])
					}
					continue
				}
				sb.WriteByte(src[j])
			}
			if j >= len(src) {
				return nil, fmt.Errorf("position %d: unterminated string", i)
			}
			out = append(out, etok{eString, sb.String(), i})
			i = j + 1
		case c == '-' || (c >= '0' && c <= '9'):
			j := i + 1
			for j < len(src) && (src[j] == '.' || (src[j] >= '0' && src[j] <= '9')) {
				j++
			}
			out = append(out, etok{eNumber, src[i:j], i})
			i = j
		case c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			j := i + 1
			for j < len(src) && (src[j] == '_' || src[j] == '-' || (src[j] >= 'a' && src[j] <= 'z') ||
				(src[j] >= 'A' && src[j] <= 'Z') || (src[j] >= '0' && src[j] <= '9')) {
				j++
			}
			out = append(out, etok{eIdent, src[i:j], i})
			i = j
		default:
			return nil, fmt.Errorf("position %d: unexpected character %q", i, c)
		}
	}
	return append(out, etok{eEOF, "", len(src)}), nil
}

// Expr is a parsed branch condition.
type Expr interface {
	eval(results map[string]any) bool
	// Refs appends the node IDs this expression reads.
	refs(dst []string) []string
}

type orExpr struct{ l, r Expr }
type andExpr struct{ l, r Expr }
type cmpExpr struct {
	node string
	path []string // after "result"
	op   string
	lit  any // string, float64, bool, nil, or []any
}

func (e orExpr) eval(r map[string]any) bool  { return e.l.eval(r) || e.r.eval(r) }
func (e andExpr) eval(r map[string]any) bool { return e.l.eval(r) && e.r.eval(r) }
func (e orExpr) refs(d []string) []string    { return e.r.refs(e.l.refs(d)) }
func (e andExpr) refs(d []string) []string   { return e.r.refs(e.l.refs(d)) }
func (e cmpExpr) refs(d []string) []string   { return append(d, e.node) }
func (e cmpExpr) eval(r map[string]any) bool {
	v := lookup(r[e.node], e.path)
	switch e.op {
	case "==":
		return jsonEqual(v, e.lit)
	case "!=":
		return !jsonEqual(v, e.lit)
	case "<", ">":
		a, ok1 := toFloat(v)
		b, ok2 := toFloat(e.lit)
		if !ok1 || !ok2 {
			return false
		}
		if e.op == "<" {
			return a < b
		}
		return a > b
	case "in":
		for _, x := range e.lit.([]any) {
			if jsonEqual(v, x) {
				return true
			}
		}
	}
	return false
}

func lookup(v any, path []string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func jsonEqual(a, b any) bool {
	if fa, ok := toFloat(a); ok {
		fb, ok := toFloat(b)
		return ok && fa == fb
	}
	switch av := a.(type) {
	case nil:
		return b == nil
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	}
	return false // objects and arrays never compare equal to a literal
}

// Eval evaluates the expression against node results (node ID -> decoded
// JSON result, as stored in jobs.result).
func Eval(e Expr, results map[string]any) bool { return e.eval(results) }

// Refs returns the distinct node IDs an expression reads.
func Refs(e Expr) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range e.refs(nil) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// maxExprLen bounds parser work; conditions are short by nature.
const maxExprLen = 1024

// ParseExpr parses a branch condition.
func ParseExpr(src string) (Expr, error) {
	if len(src) > maxExprLen {
		return nil, fmt.Errorf("branch expression longer than %d bytes", maxExprLen)
	}
	toks, err := elex(src)
	if err != nil {
		return nil, fmt.Errorf("branch expression: %w", err)
	}
	p := &eparser{toks: toks}
	e, err := p.or(0)
	if err != nil {
		return nil, fmt.Errorf("branch expression: %w", err)
	}
	if t := p.peek(); t.kind != eEOF {
		return nil, fmt.Errorf("branch expression: position %d: unexpected %q", t.pos, t.text)
	}
	return e, nil
}

type eparser struct {
	toks []etok
	i    int
}

// maxDepth bounds parenthesis nesting so hostile input cannot blow the stack.
const maxDepth = 32

func (p *eparser) peek() etok { return p.toks[p.i] }
func (p *eparser) next() etok { t := p.toks[p.i]; p.i++; return t }
func (p *eparser) expect(k ekind, what string) (etok, error) {
	t := p.next()
	if t.kind != k {
		return t, fmt.Errorf("position %d: expected %s, got %q", t.pos, what, t.text)
	}
	return t, nil
}

func (p *eparser) or(depth int) (Expr, error) {
	l, err := p.and(depth)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == eOr {
		p.next()
		r, err := p.and(depth)
		if err != nil {
			return nil, err
		}
		l = orExpr{l, r}
	}
	return l, nil
}

func (p *eparser) and(depth int) (Expr, error) {
	l, err := p.primary(depth)
	if err != nil {
		return nil, err
	}
	for p.peek().kind == eAnd {
		p.next()
		r, err := p.primary(depth)
		if err != nil {
			return nil, err
		}
		l = andExpr{l, r}
	}
	return l, nil
}

func (p *eparser) primary(depth int) (Expr, error) {
	if p.peek().kind == eLParen {
		if depth >= maxDepth {
			return nil, fmt.Errorf("position %d: nesting deeper than %d", p.peek().pos, maxDepth)
		}
		p.next()
		e, err := p.or(depth + 1)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(eRParen, "')'"); err != nil {
			return nil, err
		}
		return e, nil
	}
	return p.comparison()
}

func (p *eparser) comparison() (Expr, error) {
	if _, err := p.expect(eDollar, "'$' or '('"); err != nil {
		return nil, err
	}
	if _, err := p.expect(eDot, "'.'"); err != nil {
		return nil, err
	}
	node, err := p.expect(eIdent, "node name")
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(eDot, "'.result'"); err != nil {
		return nil, err
	}
	res, err := p.expect(eIdent, "'result'")
	if err != nil {
		return nil, err
	}
	if res.text != "result" {
		return nil, fmt.Errorf("position %d: only $.<node>.result.<path> is readable, got %q", res.pos, res.text)
	}
	c := cmpExpr{node: node.text}
	for p.peek().kind == eDot {
		p.next()
		f, err := p.expect(eIdent, "field name")
		if err != nil {
			return nil, err
		}
		c.path = append(c.path, f.text)
	}
	op := p.next()
	switch {
	case op.kind == eOp:
		c.op = op.text
	case op.kind == eIdent && op.text == "in":
		c.op = "in"
	default:
		return nil, fmt.Errorf("position %d: expected ==, !=, <, > or in, got %q", op.pos, op.text)
	}
	lit, err := p.literal(c.op == "in")
	if err != nil {
		return nil, err
	}
	c.lit = lit
	return c, nil
}

func (p *eparser) literal(list bool) (any, error) {
	if list {
		if _, err := p.expect(eLBrack, "'[' after in"); err != nil {
			return nil, err
		}
		var items []any
		for {
			v, err := p.literal(false)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
			t := p.next()
			if t.kind == eRBrack {
				return items, nil
			}
			if t.kind != eComma {
				return nil, fmt.Errorf("position %d: expected ',' or ']', got %q", t.pos, t.text)
			}
		}
	}
	t := p.next()
	switch t.kind {
	case eString:
		return t.text, nil
	case eNumber:
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, fmt.Errorf("position %d: bad number %q", t.pos, t.text)
		}
		return f, nil
	case eIdent:
		switch t.text {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
	}
	return nil, fmt.Errorf("position %d: expected a literal, got %q", t.pos, t.text)
}
