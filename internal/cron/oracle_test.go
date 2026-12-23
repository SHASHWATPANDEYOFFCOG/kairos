package cron

import (
	"fmt"
	"strings"
	"testing"
	"time"

	robfig "github.com/robfig/cron/v3"
	"pgregory.net/rapid"
)

// Differential test (architecture §6.6, ADR-007): our parser must agree with
// robfig/cron/v3 on random expressions, except for the intended differences
// listed in differences_test.go. robfig is imported only here, in tests.

var fieldBounds = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}

var monthNames = []string{"", "JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
var dowNames = []string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}

func genValue(t *rapid.T, field, v int, label string) string {
	if field == 3 && rapid.Bool().Draw(t, label+"name") {
		return monthNames[v]
	}
	if field == 4 && rapid.Bool().Draw(t, label+"name") {
		return dowNames[v]
	}
	return fmt.Sprint(v)
}

func genItem(t *rapid.T, field int, label string) string {
	lo, hi := fieldBounds[field][0], fieldBounds[field][1]
	switch rapid.IntRange(0, 5).Draw(t, label+"kind") {
	case 0:
		return "*"
	case 1:
		return fmt.Sprintf("*/%d", rapid.IntRange(1, hi-lo+1).Draw(t, label+"step"))
	case 2:
		return genValue(t, field, rapid.IntRange(lo, hi).Draw(t, label+"v"), label)
	case 3:
		a := rapid.IntRange(lo, hi).Draw(t, label+"a")
		b := rapid.IntRange(a, hi).Draw(t, label+"b")
		return genValue(t, field, a, label+"a") + "-" + genValue(t, field, b, label+"b")
	case 4:
		a := rapid.IntRange(lo, hi).Draw(t, label+"a")
		b := rapid.IntRange(a, hi).Draw(t, label+"b")
		return fmt.Sprintf("%d-%d/%d", a, b, rapid.IntRange(1, hi-lo+1).Draw(t, label+"step"))
	default:
		return fmt.Sprintf("%d/%d", rapid.IntRange(lo, hi).Draw(t, label+"v"), rapid.IntRange(1, hi-lo+1).Draw(t, label+"step"))
	}
}

func genExpr(t *rapid.T) string {
	fields := make([]string, 5)
	for f := range 5 {
		n := rapid.IntRange(1, 3).Draw(t, fmt.Sprintf("f%dn", f))
		items := make([]string, n)
		for i := range items {
			items[i] = genItem(t, f, fmt.Sprintf("f%di%d", f, i))
		}
		fields[f] = strings.Join(items, ",")
	}
	return strings.Join(fields, " ")
}

func TestDifferentialAgainstRobfig(t *testing.T) {
	// Asia/Kolkata has had no DST since 1945, so it exercises a non-UTC zone
	// without hitting the documented DST differences.
	ist, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	locs := []*time.Location{time.UTC, ist}

	rapid.Check(t, func(t *rapid.T) {
		expr := genExpr(t)
		if reason := intendedDifference(expr); reason != "" {
			t.Skip(reason)
		}
		loc := locs[rapid.IntRange(0, 1).Draw(t, "loc")]
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).
			Add(time.Duration(rapid.Int64Range(0, 3*365*24*60).Draw(t, "startMin")) * time.Minute).In(loc)

		ours, ourErr := Parse(expr)
		theirs, theirErr := robfig.ParseStandard(expr)
		if theirErr != nil {
			t.Fatalf("generator produced %q which robfig rejects: %v", expr, theirErr)
		}
		if ourErr != nil {
			// We reject expressions that can never fire; robfig accepts them
			// and returns the zero time from Next.
			if theirs.Next(start).IsZero() {
				return
			}
			t.Fatalf("we reject %q (%v) but robfig accepts it", expr, ourErr)
		}

		a, b := start, start
		for i := range 5 {
			f, err := ours.Next(a, loc)
			want := theirs.Next(b)
			if err != nil {
				if want.IsZero() {
					return
				}
				t.Fatalf("%q fire %d: our error %v, robfig %v", expr, i, err, want)
			}
			if !f.At.Equal(want) {
				t.Fatalf("%q in %s after %v: fire %d ours=%v robfig=%v", expr, loc, a, i, f.At, want)
			}
			a, b = f.At, want
		}
	})
}

// Property (architecture §13): next-fire is strictly increasing.
func TestNextMonotonic(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		expr := genExpr(t)
		s, err := Parse(expr)
		if err != nil {
			return
		}
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).
			Add(time.Duration(rapid.Int64Range(0, 365*24*60).Draw(t, "startMin")) * time.Minute)
		for range 10 {
			f, err := s.Next(at, ny)
			if err != nil {
				return
			}
			if !f.At.After(at) {
				t.Fatalf("%q: Next(%v) = %v is not after it", expr, at, f.At)
			}
			at = f.At
		}
	})
}
