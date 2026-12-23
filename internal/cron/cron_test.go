package cron

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func utc(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseErrors(t *testing.T) {
	cases := []struct{ expr, wantSubstr string }{
		{"", "expected 5 fields"},
		{"* * * *", "expected 5 fields"},
		{"60 * * * *", "minute field"},
		{"* 24 * * *", "hour field"},
		{"* * 0 * *", "day-of-month field"},
		{"* * * 13 *", "month field"},
		{"* * * * 8", "day-of-week field"},
		{"5-1 * * * *", "backwards"},
		{"*/0 * * * *", "step must be at least 1"},
		{"*/ * * * *", "expected step number"},
		{"1,,2 * * * *", "expected '*', number or name"},
		{"* * * FOO *", "unknown name"},
		{"? * * * *", "only allowed in day fields"},
		{"1.5 * * * *", "unexpected character"},
		{"@every 5m", "unknown macro"},
		{"0 0 30 2 *", "never fires"},
		{"1-2-3 * * * *", "expected ',' or end of field"},
	}
	for _, c := range cases {
		_, err := Parse(c.expr)
		if err == nil || !strings.Contains(err.Error(), c.wantSubstr) {
			t.Errorf("Parse(%q) err = %v, want substring %q", c.expr, err, c.wantSubstr)
		}
	}
}

func TestParseAST(t *testing.T) {
	a, err := ParseAST("*/15 9-17 * JAN-MAR mon,wed,FRI")
	if err != nil {
		t.Fatal(err)
	}
	if it := a.Fields[0].Items[0]; !it.Star || it.Step != 15 {
		t.Errorf("minute item = %+v", it)
	}
	if it := a.Fields[1].Items[0]; !it.HasRange || it.Lo != 9 || it.Hi != 17 {
		t.Errorf("hour item = %+v", it)
	}
	if it := a.Fields[3].Items[0]; it.Lo != 1 || it.Hi != 3 {
		t.Errorf("month item = %+v", it)
	}
	if got := len(a.Fields[4].Items); got != 3 {
		t.Errorf("dow items = %d, want 3", got)
	}
	m, err := ParseAST("@Daily")
	if err != nil || m.Macro != "@daily" || m.Fields[1].Items[0].Lo != 0 {
		t.Errorf("macro AST = %+v, %v", m, err)
	}
}

func TestNextTable(t *testing.T) {
	cases := []struct {
		expr, after string
		want        []string
	}{
		{"*/15 * * * *", "2026-01-01 00:07", []string{"2026-01-01 00:15", "2026-01-01 00:30", "2026-01-01 00:45"}},
		{"0 9 * * MON-FRI", "2026-01-02 10:00", []string{"2026-01-05 09:00", "2026-01-06 09:00"}}, // Fri -> Mon
		{"0 0 1 * MON", "2026-01-01 00:00", []string{"2026-01-05 00:00", "2026-01-12 00:00"}},     // OR semantics
		{"0 0 29 2 *", "2026-01-01 00:00", []string{"2028-02-29 00:00", "2032-02-29 00:00"}},
		{"@hourly", "2026-01-01 00:00", []string{"2026-01-01 01:00"}},
		{"0 0 * * 7", "2026-01-01 00:00", []string{"2026-01-04 00:00"}}, // 7 = Sunday
		{"30 5/6 * * *", "2026-01-01 00:00", []string{"2026-01-01 05:30", "2026-01-01 11:30", "2026-01-01 17:30", "2026-01-01 23:30"}},
		{"0 12 * * *", "2026-01-01 12:00", []string{"2026-01-02 12:00"}}, // strictly after
	}
	for _, c := range cases {
		s, err := Parse(c.expr)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.expr, err)
		}
		fires, err := s.NextN(utc(c.after), time.UTC, len(c.want))
		if err != nil {
			t.Fatal(err)
		}
		for i, w := range c.want {
			if got := fires[i].At.UTC().Format("2006-01-02 15:04"); got != w {
				t.Errorf("%q after %s: fire %d = %s, want %s", c.expr, c.after, i, got, w)
			}
		}
	}
}

// Required by architecture §6.6: "30 2 * * *" in America/New_York fires exactly once on
// the spring-forward and fall-back days; Asia/Kolkata is the no-DST baseline.
func TestDSTNewYork(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	s, _ := Parse("30 2 * * *")

	// 2026 spring-forward: Sun 8 Mar, 02:00 EST -> 03:00 EDT. 02:30 does not exist.
	fires, _ := s.NextN(time.Date(2026, 3, 7, 12, 0, 0, 0, ny), ny, 2)
	if got, want := fires[0].At.UTC(), utc("2026-03-08 07:00"); !got.Equal(want) { // 03:00 EDT
		t.Errorf("spring-forward fire = %v, want %v (first instant after the gap)", got, want)
	}
	if fires[0].Note != NoteGap {
		t.Errorf("spring-forward note = %v, want NoteGap", fires[0].Note)
	}
	if got, want := fires[1].At.UTC(), utc("2026-03-09 06:30"); !got.Equal(want) { // 02:30 EDT next day
		t.Errorf("day after spring-forward = %v, want %v", got, want)
	}

	// 2026 fall-back: Sun 1 Nov, 02:00 EDT -> 01:00 EST. 02:30 occurs once (EST).
	fires, _ = s.NextN(time.Date(2026, 10, 31, 12, 0, 0, 0, ny), ny, 2)
	if got, want := fires[0].At.UTC(), utc("2026-11-01 07:30"); !got.Equal(want) {
		t.Errorf("fall-back fire = %v, want %v", got, want)
	}
	if got, want := fires[1].At.UTC(), utc("2026-11-02 07:30"); !got.Equal(want) {
		t.Errorf("day after fall-back = %v, want %v", got, want)
	}

	// The repeated hour: 01:30 happens at 05:30 UTC (EDT) and 06:30 UTC (EST).
	// It must fire once, at the first occurrence, and not again an hour later.
	s130, _ := Parse("30 1 * * *")
	fires, _ = s130.NextN(time.Date(2026, 10, 31, 12, 0, 0, 0, ny), ny, 2)
	if got, want := fires[0].At.UTC(), utc("2026-11-01 05:30"); !got.Equal(want) || fires[0].Note != NoteAmbiguous {
		t.Errorf("ambiguous fire = %v (note %v), want %v first occurrence", got, fires[0].Note, want)
	}
	if got, want := fires[1].At.UTC(), utc("2026-11-02 06:30"); !got.Equal(want) {
		t.Errorf("after ambiguous = %v, want %v (no second fire at 06:30 UTC on Nov 1)", got, want)
	}
}

// Several wall times inside one gap collapse onto one fire.
func TestDSTGapCollapses(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	s, _ := Parse("*/15 2 * * *")
	fires, _ := s.NextN(time.Date(2026, 3, 8, 0, 0, 0, 0, ny), ny, 2)
	if !fires[0].At.Equal(utc("2026-03-08 07:00")) {
		t.Errorf("first gap fire = %v", fires[0].At.UTC())
	}
	if !fires[1].At.Equal(utc("2026-03-09 06:00")) { // next day 02:00 EDT
		t.Errorf("second fire = %v; gap times must not fire more than once", fires[1].At.UTC())
	}
}

func TestKolkataBaseline(t *testing.T) {
	ist := mustLoc(t, "Asia/Kolkata")
	s, _ := Parse("30 2 * * *")
	fires, _ := s.NextN(time.Date(2026, 3, 1, 0, 0, 0, 0, ist), ist, 300)
	for i := 1; i < len(fires); i++ {
		if d := fires[i].At.Sub(fires[i-1].At); d != 24*time.Hour {
			t.Fatalf("Kolkata fire %d is %v after the previous one, want 24h", i, d)
		}
		if fires[i].Note != NoteNone {
			t.Fatalf("unexpected DST note in Kolkata: %v", fires[i])
		}
	}
}

func TestPreviewWarnings(t *testing.T) {
	ny := mustLoc(t, "America/New_York")
	s, _ := Parse("30 2 * * *")
	_, warns, err := Preview(s, ny, time.Date(2026, 3, 7, 12, 0, 0, 0, ny), 3)
	if err != nil || len(warns) != 1 || !strings.Contains(warns[0], "spring forward") {
		t.Fatalf("warnings = %v, err = %v", warns, err)
	}
}

func TestMisfirePolicies(t *testing.T) {
	s, _ := Parse("*/10 * * * *")
	next := utc("2026-01-01 00:00")
	now := utc("2026-01-01 00:35") // due: 00:00, 00:10, 00:20, 00:30

	p, _ := PlanFires(s, time.UTC, next, now, MisfireFireAll)
	if len(p.Fires) != 4 || !p.Fires[0].Equal(next) || !p.NextFireAt.Equal(utc("2026-01-01 00:40")) {
		t.Errorf("fire_all = %+v", p)
	}
	p, _ = PlanFires(s, time.UTC, next, now, MisfireFireOnce)
	if len(p.Fires) != 1 || !p.Fires[0].Equal(utc("2026-01-01 00:30")) {
		t.Errorf("fire_once = %+v", p)
	}
	p, _ = PlanFires(s, time.UTC, next, now, MisfireSkip) // latest is 5 min old
	if len(p.Fires) != 0 {
		t.Errorf("skip with stale latest = %+v, want no fires", p)
	}
	p, _ = PlanFires(s, time.UTC, next, utc("2026-01-01 00:30"), MisfireSkip)
	if len(p.Fires) != 1 {
		t.Errorf("skip with fresh latest = %+v, want one fire", p)
	}
	p, _ = PlanFires(s, time.UTC, utc("2026-01-01 00:40"), now, MisfireFireAll)
	if len(p.Fires) != 0 || !p.NextFireAt.Equal(utc("2026-01-01 00:40")) {
		t.Errorf("not yet due = %+v", p)
	}
}

func TestFireAllCap(t *testing.T) {
	s, _ := Parse("* * * * *")
	start := utc("2026-01-01 00:00")
	now := start.Add(1000 * time.Minute)
	p, _ := PlanFires(s, time.UTC, start, now, MisfireFireAll)
	if len(p.Fires) != FireAllCap {
		t.Fatalf("fire_all produced %d fires, want cap %d", len(p.Fires), FireAllCap)
	}
	if !p.Fires[len(p.Fires)-1].Equal(now) {
		t.Fatalf("cap must keep the most recent fires; last = %v", p.Fires[len(p.Fires)-1])
	}
}

func TestErrNoFireIsExported(t *testing.T) {
	if !errors.Is(ErrNoFire, ErrNoFire) {
		t.Fatal("sentinel broken")
	}
}

// Regression (found by TestDifferentialAgainstRobfig): open-ended day-of-week
// items must not wrap onto Sunday via the 7 alias.
func TestDowOpenRangeDoesNotWrap(t *testing.T) {
	for _, expr := range []string{"0 0 * * 1/1", "0 0 * * 1/2", "0 0 * * 5/2"} {
		s, err := Parse(expr)
		if err != nil {
			t.Fatal(err)
		}
		if s.dow&1 != 0 {
			t.Errorf("%q includes Sunday", expr)
		}
	}
	s, _ := Parse("0 0 * * 5-7") // explicit 7 still means Sunday
	if s.dow&1 == 0 {
		t.Error(`"5-7" should include Sunday`)
	}
}
