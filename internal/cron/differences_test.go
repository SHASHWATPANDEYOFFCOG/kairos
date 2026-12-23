package cron

import "strings"

// Intended differences from robfig/cron/v3 (architecture §6.6 requires them listed in
// a test file). The differential test skips expressions that hit one.
//
//  1. Day-field "star" detection. We follow Vixie cron: a day field is
//     unrestricted when its first character is '*' (so "*/2" counts as star,
//     and "5,*" does not). robfig instead marks a field as star only if some
//     item is '*' with step 1. The difference changes the DOM/DOW AND-vs-OR
//     rule when the other day field is restricted.
//  2. DST. In zones with daylight saving we fire a spring-forward gap time at
//     the first instant after the gap, and a repeated fall-back time once, at
//     its first occurrence (ADR-007). robfig differs on both. The oracle test
//     therefore runs only in UTC and Asia/Kolkata; DST is covered by explicit
//     tests in cron_test.go.
//  3. Day-of-week 7. We accept 7 as Sunday (Vixie); robfig rejects it. The
//     generator never produces 7.
//  4. Impossible schedules ("0 0 30 2 *"). We reject them at parse time;
//     robfig accepts them and Next returns the zero time.
//  5. Descriptors. We support only @yearly/@annually/@monthly/@weekly/@daily/
//     @midnight/@hourly; robfig also has "@every <duration>", which is not cron.

// intendedDifference returns a non-empty reason when expr's meaning differs
// between the two implementations by design.
func intendedDifference(expr string) string {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return ""
	}
	dom, dow := f[2], f[4]
	vixieDomStar, vixieDowStar := strings.HasPrefix(dom, "*"), strings.HasPrefix(dow, "*")
	robfigDomStar, robfigDowStar := robfigStar(dom), robfigStar(dow)
	vixieAnd := vixieDomStar || vixieDowStar
	robfigAnd := robfigDomStar || robfigDowStar
	if vixieAnd != robfigAnd {
		return "difference 1: day-field star detection (Vixie vs robfig)"
	}
	return ""
}

// robfigStar mirrors robfig's starBit rule: any comma item that is "*" or "?"
// with no step greater than 1.
func robfigStar(field string) bool {
	for item := range strings.SplitSeq(field, ",") {
		base, step, hasStep := strings.Cut(item, "/")
		if (base == "*" || base == "?") && (!hasStep || step == "1") {
			return true
		}
	}
	return false
}
