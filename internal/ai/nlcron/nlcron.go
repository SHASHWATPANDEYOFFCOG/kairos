// Package nlcron turns plain-English schedule descriptions into 5-field cron
// expressions (architecture §7.8). It is rule-based and deterministic: the result is
// always re-validated by Kairos's own cron parser, and anything it cannot
// express exactly is refused with a reason rather than approximated silently.
package nlcron

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/cron"
)

// Draft is a proposed schedule.
type Draft struct {
	Cron        string
	Timezone    string
	Misfire     string // skip | fire_once | fire_all
	Explanation string
	Assumptions []string
}

// Unsupported explains why a description can't be expressed as one cron line.
type Unsupported struct{ Reason string }

func (u *Unsupported) Error() string { return u.Reason }

var zones = []struct {
	re   *regexp.Regexp
	zone string
}{
	{regexp.MustCompile(`\b(ist|india|indian time|kolkata|mumbai|delhi|bangalore|bengaluru)\b`), "Asia/Kolkata"},
	{regexp.MustCompile(`\b(utc|gmt|zulu)\b`), "UTC"},
	{regexp.MustCompile(`\b(pst|pdt|pt|pacific( time)?|california|san francisco|los angeles|seattle)\b`), "America/Los_Angeles"},
	{regexp.MustCompile(`\b(est|edt|et|eastern( time)?|new york|nyc|boston)\b`), "America/New_York"},
	{regexp.MustCompile(`\b(cst|cdt|central( time)?|chicago)\b`), "America/Chicago"},
	{regexp.MustCompile(`\b(mst|mdt|mountain( time)?|denver)\b`), "America/Denver"},
	{regexp.MustCompile(`\b(bst|uk time|london)\b`), "Europe/London"},
	{regexp.MustCompile(`\b(cet|cest|berlin|paris|amsterdam|madrid)\b`), "Europe/Berlin"},
	{regexp.MustCompile(`\b(jst|tokyo|japan)\b`), "Asia/Tokyo"},
	{regexp.MustCompile(`\b(sgt|singapore)\b`), "Asia/Singapore"},
	{regexp.MustCompile(`\b(aest|aedt|sydney|melbourne)\b`), "Australia/Sydney"},
}

var (
	ianaRe      = regexp.MustCompile(`\b([A-Z][A-Za-z]+/[A-Z][A-Za-z_]+(?:/[A-Z][A-Za-z_]+)?)\b`)
	secondsRe   = regexp.MustCompile(`\bevery\s+(\d+\s+)?sec(ond)?s?\b`)
	everyMinRe  = regexp.MustCompile(`\bevery\s+(\d+)\s*(minutes|minute|mins|min|m)\b`)
	everyHourRe = regexp.MustCompile(`\bevery\s+(\d+)\s*(hours|hour|hrs|hr|h)\b`)
	everyDaysRe = regexp.MustCompile(`\bevery\s+(\d+)\s*days?\b`)
	pastRe      = regexp.MustCompile(`\b(?:at\s+)?(\d{1,2})\s+(?:minutes?\s+)?past(?:\s+the|\s+every|\s+each)?\s+hour\b|\bat\s+:(\d{2})\b|\bat\s+minute\s+(\d{1,2})\b`)
	timeRe      = regexp.MustCompile(`\b(\d{1,2})(?::(\d{2}))?\s*(am|pm)\b|\b(\d{1,2}):(\d{2})\b|\bat\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\b`)
	betweenRe   = regexp.MustCompile(`\b(?:between|from)\s+(\d{1,2}(?::\d{2})?\s*(?:am|pm)?|noon|midnight)\s+(?:and|to|until|till|-)\s+(\d{1,2}(?::\d{2})?\s*(?:am|pm)?|noon|midnight)\b`)
	domRe       = regexp.MustCompile(`\b(?:on\s+)?(?:the\s+)?(\d{1,2})(?:st|nd|rd|th)\b(?:\s+(?:day\s+)?of\s+(?:each|every|the)\s+month)?`)
	nthDayRe    = regexp.MustCompile(`\b(first|second|third|fourth|last|1st|2nd|3rd|4th)\s+(monday|tuesday|wednesday|thursday|friday|saturday|sunday|weekday|day)\b`)
	rangeDayRe  = regexp.MustCompile(`\b(mon|tue|wed|thu|fri|sat|sun)[a-z]*\s*(?:-|to|through|thru|until)\s*(mon|tue|wed|thu|fri|sat|sun)[a-z]*\b`)
	dayNameRe   = regexp.MustCompile(`\b(mon|tues|tue|wednes|wed|thurs|thur|thu|fri|satur|sat|sun)(day)?s?\b`)
	monthRe     = regexp.MustCompile(`\b(january|february|march|april|may|june|july|august|september|october|november|december|jan|feb|mar|apr|jun|jul|aug|sep|sept|oct|nov|dec)\b`)
)

var dayNum = map[string]int{"sun": 0, "mon": 1, "tue": 2, "tues": 2, "wed": 3, "wednes": 3, "thu": 4, "thur": 4, "thurs": 4, "fri": 5, "sat": 6, "satur": 6}
var dayName = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
var monthNum = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "sept": 9, "oct": 10, "nov": 11, "dec": 12}

type clock struct{ h, m int }

func (c clock) String() string { return fmt.Sprintf("%02d:%02d", c.h, c.m) }

// Parse drafts a schedule. defaultTZ applies when the text names no zone.
func Parse(desc, defaultTZ string) (Draft, error) {
	raw := strings.TrimSpace(desc)
	if raw == "" {
		return Draft{}, &Unsupported{"describe when the job should run, for example \"every weekday at 9am IST\""}
	}
	if len(raw) > 500 {
		return Draft{}, &Unsupported{"keep the description under 500 characters"}
	}
	d := Draft{}
	s := " " + strings.ToLower(raw) + " "
	s = strings.NewReplacer("a.m.", "am", "p.m.", "pm", "o'clock", "", "o’clock", "", ",", " ", ";", " ").Replace(s)
	s = strings.Join(strings.Fields(s), " ")

	// Timezone: an explicit IANA name wins, then common abbreviations and cities.
	if m := ianaRe.FindString(raw); m != "" {
		if _, err := time.LoadLocation(m); err == nil {
			d.Timezone = m
			s = strings.ReplaceAll(s, strings.ToLower(m), " ")
		}
	}
	if d.Timezone == "" {
		for _, z := range zones {
			if loc := z.re.FindStringIndex(s); loc != nil {
				d.Timezone = z.zone
				s = s[:loc[0]] + " " + s[loc[1]:]
				break
			}
		}
	}
	if d.Timezone == "" {
		d.Timezone = defaultTZ
		if d.Timezone == "" {
			d.Timezone = "UTC"
		}
		d.Assumptions = append(d.Assumptions, "No timezone given; using "+d.Timezone+".")
	}
	if _, err := time.LoadLocation(d.Timezone); err != nil {
		return Draft{}, &Unsupported{"unknown timezone " + d.Timezone}
	}

	switch {
	case secondsRe.MatchString(s):
		return Draft{}, &Unsupported{"cron schedules have one-minute resolution; use \"every minute\" or a worker-side loop"}
	case nthDayRe.MatchString(s):
		return Draft{}, &Unsupported{"\"" + nthDayRe.FindString(s) + "\" can't be written as one standard cron line (cron has no nth-weekday or last-day field); schedule the closest day range and check the date in the handler"}
	case strings.Contains(s, "every other") || strings.Contains(s, "fortnight") || strings.Contains(s, "biweekly") || strings.Contains(s, "bi-weekly"):
		return Draft{}, &Unsupported{"cron can't express \"every other\" week or day exactly; schedule weekly and skip alternate runs in the handler"}
	case strings.Contains(s, "quarter"):
		return Draft{}, &Unsupported{"for quarterly runs, name the months, e.g. \"on the 1st of jan, apr, jul and oct at 6am\""}
	}

	// Days of week.
	var dows []int
	dowLabel := ""
	switch {
	case regexp.MustCompile(`\b(weekdays?|working days?|business days?|workdays?)\b`).MatchString(s):
		dows, dowLabel = []int{1, 2, 3, 4, 5}, "on weekdays (Monday to Friday)"
	case regexp.MustCompile(`\bweekends?\b`).MatchString(s):
		dows, dowLabel = []int{0, 6}, "on weekends"
	case rangeDayRe.MatchString(s):
		m := rangeDayRe.FindStringSubmatch(s)
		a, b := dayNum[m[1]], dayNum[m[2]]
		for i := a; ; i = (i + 1) % 7 {
			dows = append(dows, i)
			if i == b {
				break
			}
		}
		dowLabel = "from " + dayName[a] + " to " + dayName[b]
		s = rangeDayRe.ReplaceAllString(s, " ")
	default:
		for _, m := range dayNameRe.FindAllStringSubmatch(s, -1) {
			n := dayNum[m[1]]
			if !slices.Contains(dows, n) {
				dows = append(dows, n)
			}
		}
		slices.Sort(dows)
		if len(dows) > 0 {
			names := make([]string, len(dows))
			for i, n := range dows {
				names[i] = dayName[n]
			}
			dowLabel = "on " + joinAnd(names)
		}
	}

	// Months.
	var months []int
	for _, m := range monthRe.FindAllStringSubmatch(s, -1) {
		if m[1] == "may" && !regexp.MustCompile(`\b(in|of|on)\s+may\b|\bmay\s+\d`).MatchString(s) {
			continue // the verb
		}
		if n := monthNum[m[1][:3]]; !slices.Contains(months, n) {
			months = append(months, n)
		}
	}
	slices.Sort(months)

	// Hour window ("business hours", "between 9am and 5pm").
	winLo, winHi := -1, -1
	if regexp.MustCompile(`\b(business|working|office|work) hours\b`).MatchString(s) {
		winLo, winHi = 9, 17
		d.Assumptions = append(d.Assumptions, "Business hours taken as 09:00–17:59.")
		if dows == nil {
			dows, dowLabel = []int{1, 2, 3, 4, 5}, "on weekdays (Monday to Friday)"
			d.Assumptions = append(d.Assumptions, "Business hours imply weekdays.")
		}
	}
	if m := betweenRe.FindStringSubmatch(s); m != nil {
		a, okA := parseClock(m[1])
		b, okB := parseClock(m[2])
		if !okA || !okB {
			return Draft{}, &Unsupported{"couldn't read the time window \"" + m[0] + "\""}
		}
		if b.h == 0 && b.m == 0 {
			b.h = 24
		}
		if b.h <= a.h {
			return Draft{}, &Unsupported{"time windows that cross midnight need two schedules"}
		}
		winLo, winHi = a.h, b.h-1
		if b.m > 0 {
			winHi = b.h
		}
		if a.m != 0 {
			d.Assumptions = append(d.Assumptions, fmt.Sprintf("The window starts at the top of hour %02d (cron windows are whole hours).", a.h))
		}
		d.Assumptions = append(d.Assumptions, fmt.Sprintf("Window taken as %02d:00–%02d:59.", winLo, winHi))
		s = strings.Replace(s, m[0], " ", 1)
	}
	hourWindow := func() string {
		if winLo < 0 {
			return "*"
		}
		return fmt.Sprintf("%d-%d", winLo, winHi)
	}

	// Day of month.
	var doms []int
	for _, m := range domRe.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > 31 {
			return Draft{}, &Unsupported{fmt.Sprintf("day %d doesn't exist", n)}
		}
		if !slices.Contains(doms, n) {
			doms = append(doms, n)
		}
	}
	slices.Sort(doms)
	if slices.ContainsFunc(doms, func(n int) bool { return n > 28 }) {
		d.Assumptions = append(d.Assumptions, "Months without that day are skipped (cron does not move the run to the last day).")
	}
	monthly := regexp.MustCompile(`\b(monthly|every month|each month|once a month)\b`).MatchString(s)
	yearly := regexp.MustCompile(`\b(yearly|annually|every year|once a year)\b`).MatchString(s)
	if (monthly || yearly) && doms == nil {
		doms = []int{1}
		d.Assumptions = append(d.Assumptions, "No day given; using the 1st.")
	}
	if yearly && months == nil {
		months = []int{1}
		d.Assumptions = append(d.Assumptions, "No month given; using January.")
	}
	if doms != nil && dows != nil {
		return Draft{}, &Unsupported{"combining a day of the month with a weekday means \"either\" in cron, not \"both\"; pick one, or check the other condition in the handler"}
	}

	minute, hour := "", ""
	var expl []string

	if m := everyMinRe.FindStringSubmatch(s); m != nil || regexp.MustCompile(`\bevery minute\b|\beach minute\b`).MatchString(s) {
		n := 1
		if m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		switch {
		case n < 1 || n > 59:
			return Draft{}, &Unsupported{"minute intervals must be 1–59; use hours for longer intervals"}
		case n == 1:
			minute, expl = "*", []string{"Every minute"}
		default:
			minute, expl = "*/"+strconv.Itoa(n), []string{fmt.Sprintf("Every %d minutes", n)}
			if 60%n != 0 {
				d.Assumptions = append(d.Assumptions, fmt.Sprintf("*/%d restarts at minute 0 each hour, so the last gap of each hour is %d minutes.", n, 60%n))
			}
		}
		hour = hourWindow()
	} else if m := everyHourRe.FindStringSubmatch(s); m != nil || regexp.MustCompile(`\b(hourly|every hour|each hour|once an hour)\b`).MatchString(s) {
		n := 1
		if m != nil {
			n, _ = strconv.Atoi(m[1])
		}
		if n < 1 || n > 23 {
			return Draft{}, &Unsupported{"hour intervals must be 1–23; use \"daily\" for once a day"}
		}
		mm := 0
		if pm := pastRe.FindStringSubmatch(s); pm != nil {
			mm = atoiFirst(pm[1], pm[2], pm[3])
			if mm > 59 {
				return Draft{}, &Unsupported{"minute must be 0–59"}
			}
		}
		minute = strconv.Itoa(mm)
		switch {
		case n == 1:
			hour, expl = hourWindow(), []string{fmt.Sprintf("Every hour at minute %d", mm)}
		case winLo >= 0:
			hour, expl = fmt.Sprintf("%d-%d/%d", winLo, winHi, n), []string{fmt.Sprintf("Every %d hours at minute %d", n, mm)}
		default:
			hour, expl = "*/"+strconv.Itoa(n), []string{fmt.Sprintf("Every %d hours at minute %d", n, mm)}
			if 24%n != 0 {
				d.Assumptions = append(d.Assumptions, fmt.Sprintf("*/%d restarts at midnight, so the last gap of each day is %d hours.", n, 24%n))
			}
		}
	} else {
		times := findTimes(s)
		if len(times) == 0 {
			switch {
			case regexp.MustCompile(`\bmidnight\b|\bnightly\b|\bevery night\b`).MatchString(s):
				times = []clock{{0, 0}}
			case regexp.MustCompile(`\bnoon\b|\bmidday\b|\blunch\b`).MatchString(s):
				times = []clock{{12, 0}}
			case regexp.MustCompile(`\bmorning\b`).MatchString(s):
				times = []clock{{9, 0}}
				d.Assumptions = append(d.Assumptions, "\"Morning\" taken as 09:00.")
			case regexp.MustCompile(`\bevening\b`).MatchString(s):
				times = []clock{{18, 0}}
				d.Assumptions = append(d.Assumptions, "\"Evening\" taken as 18:00.")
			case regexp.MustCompile(`\btwice a day\b|\btwice daily\b`).MatchString(s):
				times = []clock{{9, 0}, {21, 0}}
				d.Assumptions = append(d.Assumptions, "\"Twice a day\" taken as 09:00 and 21:00.")
			case dows != nil || doms != nil || regexp.MustCompile(`\b(daily|every day|each day|once a day|everyday)\b`).MatchString(s):
				times = []clock{{0, 0}}
				d.Assumptions = append(d.Assumptions, "No time given; using 00:00.")
			}
		}
		if m := everyDaysRe.FindStringSubmatch(s); m != nil && doms == nil {
			n, _ := strconv.Atoi(m[1])
			if n < 2 || n > 15 {
				return Draft{}, &Unsupported{"day intervals must be 2–15"}
			}
			d.Assumptions = append(d.Assumptions, fmt.Sprintf("Every %d days restarts on the 1st of each month (*/%d in the day field).", n, n))
			if len(times) == 0 {
				times = []clock{{0, 0}}
			}
			return finish(d, times, "*/"+strconv.Itoa(n), "*", months, fmt.Sprintf("every %d days of the month", n))
		}
		if len(times) == 0 {
			return Draft{}, &Unsupported{"couldn't find how often to run; try \"every 15 minutes\", \"daily at 6pm\" or \"weekdays at 9am\""}
		}
		domField := "*"
		dayLabel := "every day"
		if doms != nil {
			domField = joinInts(doms)
			dayLabel = "on day " + joinAnd(intStrings(doms)) + " of the month"
		}
		dowField := "*"
		if dows != nil {
			dowField = joinInts(dows)
			dayLabel = dowLabel
		}
		return finish(d, times, domField, dowField, months, dayLabel)
	}

	// Interval schedules.
	dowField, dayLabel := "*", ""
	if dows != nil {
		dowField, dayLabel = joinInts(dows), dowLabel
	}
	domField := "*"
	if doms != nil {
		domField = joinInts(doms)
		dayLabel = "on day " + joinAnd(intStrings(doms)) + " of the month"
	}
	if winLo >= 0 {
		expl = append(expl, fmt.Sprintf("between %02d:00 and %02d:59", winLo, winHi))
	}
	if dayLabel != "" {
		expl = append(expl, dayLabel)
	}
	if months != nil {
		expl = append(expl, "in "+monthNames(months))
	}
	d.Cron = strings.Join([]string{minute, hour, domField, monthField(months), dowField}, " ")
	d.Misfire = "skip"
	d.Explanation = strings.Join(expl, ", ") + " (" + d.Timezone + ")."
	d.Assumptions = append(d.Assumptions, "Missed runs are skipped: the next one is soon, so catching up would only add load.")
	return validate(d)
}

func finish(d Draft, times []clock, domField, dowField string, months []int, dayLabel string) (Draft, error) {
	mins := map[int]bool{}
	var hours []int
	for _, t := range times {
		mins[t.m] = true
		if !slices.Contains(hours, t.h) {
			hours = append(hours, t.h)
		}
	}
	if len(mins) > 1 {
		return Draft{}, &Unsupported{"times with different minutes (" + joinAnd(clockStrings(times)) + ") need one schedule each"}
	}
	slices.Sort(hours)
	slices.SortFunc(times, func(a, b clock) int { return a.h*60 + a.m - b.h*60 - b.m })
	d.Cron = strings.Join([]string{strconv.Itoa(times[0].m), joinInts(hours), domField, monthField(months), dowField}, " ")
	d.Misfire = "fire_once"
	expl := "At " + joinAnd(clockStrings(times)) + ", " + dayLabel
	if months != nil {
		expl += ", in " + monthNames(months)
	}
	d.Explanation = expl + " (" + d.Timezone + ")."
	d.Assumptions = append(d.Assumptions, "If Kairos is down at a scheduled time, it runs once on recovery rather than skipping.")
	return validate(d)
}

// validate re-parses the expression with Kairos's own parser.
func validate(d Draft) (Draft, error) {
	if _, err := cron.Parse(d.Cron); err != nil {
		return Draft{}, &Unsupported{"internal: drafted an invalid expression " + d.Cron + ": " + err.Error()}
	}
	return d, nil
}

func findTimes(s string) []clock {
	var out []clock
	for _, m := range timeRe.FindAllStringSubmatch(s, -1) {
		var c clock
		var ok bool
		switch {
		case m[1] != "":
			c, ok = parseClock(m[1] + ":" + orZero(m[2]) + m[3])
		case m[4] != "":
			c, ok = parseClock(m[4] + ":" + m[5])
		case m[6] != "":
			c, ok = parseClock(m[6] + ":" + orZero(m[7]) + m[8])
		}
		if ok && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

var clockRe = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))?\s*(am|pm)?$`)

func parseClock(s string) (clock, bool) {
	s = strings.TrimSpace(s)
	switch s {
	case "noon":
		return clock{12, 0}, true
	case "midnight":
		return clock{0, 0}, true
	}
	m := clockRe.FindStringSubmatch(s)
	if m == nil {
		return clock{}, false
	}
	h, _ := strconv.Atoi(m[1])
	mm := 0
	if m[2] != "" {
		mm, _ = strconv.Atoi(m[2])
	}
	switch m[3] {
	case "am":
		if h == 12 {
			h = 0
		}
	case "pm":
		if h < 12 {
			h += 12
		}
	}
	if h > 23 || mm > 59 {
		return clock{}, false
	}
	return clock{h, mm}, true
}

func orZero(s string) string {
	if s == "" {
		return "00"
	}
	return s
}

func atoiFirst(xs ...string) int {
	for _, x := range xs {
		if x != "" {
			n, _ := strconv.Atoi(x)
			return n
		}
	}
	return 0
}

func joinInts(xs []int) string { return strings.Join(intStrings(xs), ",") }

func intStrings(xs []int) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = strconv.Itoa(x)
	}
	return out
}

func clockStrings(cs []clock) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.String()
	}
	return out
}

func monthField(ms []int) string {
	if ms == nil {
		return "*"
	}
	return joinInts(ms)
}

func monthNames(ms []int) string {
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = time.Month(m).String()
	}
	return joinAnd(names)
}

func joinAnd(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
