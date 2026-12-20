package cron

import (
	"fmt"
	"strings"
)

// Grammar (one field; fields are separated by whitespace):
//
//	field := item ( ',' item )*
//	item  := base ( '/' NUMBER )?
//	base  := '*' | value ( '-' value )?
//	value := NUMBER | NAME
//
// Expression := MACRO | field field field field field

// Item is one comma-separated element of a field.
type Item struct {
	Star     bool // '*' or '?'
	Lo, Hi   int  // inclusive; for Star, the field's min and max
	HasRange bool // written as a-b
	Step     int  // 0 when no '/step' was given
}

// Field is a parsed field: its items, in source order.
type Field struct{ Items []Item }

// AST is a parsed expression. Macro is set when the input was an @macro,
// in which case Fields holds its expansion.
type AST struct {
	Macro  string
	Fields [5]Field // minute, hour, day-of-month, month, day-of-week
}

type fieldSpec struct {
	name     string
	openMax  int // upper end for "*" and "N/step"; differs from max only for day-of-week
	min, max int
	names    map[string]int
}

var specs = [5]fieldSpec{
	{name: "minute", min: 0, max: 59},
	{name: "hour", min: 0, max: 23},
	{name: "day-of-month", min: 1, max: 31},
	{name: "month", min: 1, max: 12, names: map[string]int{
		"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
		"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12}},
	// 7 is accepted as an alias for Sunday (as in Vixie cron); it folds to 0.
	{name: "day-of-week", min: 0, max: 7, openMax: 6, names: map[string]int{
		"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6}},
}

var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// ParseError points at the field and position that failed.
type ParseError struct {
	Field string
	Pos   int
	Msg   string
}

func (e *ParseError) Error() string {
	if e.Field == "" {
		return "cron: " + e.Msg
	}
	return fmt.Sprintf("cron: %s field, position %d: %s", e.Field, e.Pos, e.Msg)
}

// ParseAST parses an expression into its AST without compiling it.
func ParseAST(expr string) (*AST, error) {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "@") {
		exp, ok := macros[strings.ToLower(expr)]
		if !ok {
			return nil, &ParseError{Msg: fmt.Sprintf("unknown macro %q", expr)}
		}
		a, err := ParseAST(exp)
		if err != nil {
			return nil, err
		}
		a.Macro = strings.ToLower(expr)
		return a, nil
	}
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return nil, &ParseError{Msg: fmt.Sprintf("expected 5 fields, got %d", len(parts))}
	}
	var a AST
	for i, part := range parts {
		f, err := parseField(part, specs[i])
		if err != nil {
			return nil, err
		}
		a.Fields[i] = f
	}
	return &a, nil
}

type fparser struct {
	toks []token
	i    int
	spec fieldSpec
}

func (p *fparser) peek() token { return p.toks[p.i] }
func (p *fparser) next() token { t := p.toks[p.i]; p.i++; return t }
func (p *fparser) fail(t token, format string, args ...any) error {
	return &ParseError{Field: p.spec.name, Pos: t.pos, Msg: fmt.Sprintf(format, args...)}
}

func parseField(src string, spec fieldSpec) (Field, error) {
	toks, err := lex(src)
	if err != nil {
		return Field{}, &ParseError{Field: spec.name, Msg: err.Error()}
	}
	p := &fparser{toks: toks, spec: spec}
	var f Field
	for {
		it, err := p.item()
		if err != nil {
			return Field{}, err
		}
		f.Items = append(f.Items, it)
		t := p.next()
		if t.kind == tEOF {
			return f, nil
		}
		if t.kind != tComma {
			return Field{}, p.fail(t, "expected ',' or end of field, got %s", t.kind)
		}
	}
}

func (p *fparser) item() (Item, error) {
	var it Item
	t := p.peek()
	switch t.kind {
	case tStar:
		if t.text == "?" && p.spec.name != "day-of-month" && p.spec.name != "day-of-week" {
			return it, p.fail(t, "'?' is only allowed in day fields")
		}
		p.next()
		it.Star, it.Lo, it.Hi = true, p.spec.min, p.spec.top()
	case tNumber, tName:
		lo, err := p.value()
		if err != nil {
			return it, err
		}
		it.Lo, it.Hi = lo, lo
		if p.peek().kind == tDash {
			p.next()
			hiTok := p.peek()
			hi, err := p.value()
			if err != nil {
				return it, err
			}
			if hi < lo {
				return it, p.fail(hiTok, "range %d-%d is backwards", lo, hi)
			}
			it.Hi, it.HasRange = hi, true
		}
	default:
		return it, p.fail(t, "expected '*', number or name, got %s", t.kind)
	}
	if p.peek().kind == tSlash {
		p.next()
		st := p.next()
		if st.kind != tNumber {
			return it, p.fail(st, "expected step number after '/', got %s", st.kind)
		}
		if st.num < 1 {
			return it, p.fail(st, "step must be at least 1")
		}
		it.Step = st.num
		if !it.Star && !it.HasRange {
			it.Hi = p.spec.top() // "N/step" means "N-max/step"
		}
	}
	return it, nil
}

func (p *fparser) value() (int, error) {
	t := p.next()
	switch t.kind {
	case tNumber:
		if t.num < p.spec.min || t.num > p.spec.max {
			return 0, p.fail(t, "%d is outside %d-%d", t.num, p.spec.min, p.spec.max)
		}
		return t.num, nil
	case tName:
		if v, ok := p.spec.names[t.text]; ok {
			return v, nil
		}
		return 0, p.fail(t, "unknown name %q", t.text)
	default:
		return 0, p.fail(t, "expected number or name, got %s", t.kind)
	}
}

// top is the upper bound for open-ended items. Day-of-week accepts 7 as an
// explicit alias for Sunday, but "*" and "N/step" must stop at 6 (Saturday):
// otherwise "1/1" would wrap onto Sunday. Found by the robfig differential test.
func (s fieldSpec) top() int {
	if s.openMax != 0 {
		return s.openMax
	}
	return s.max
}
