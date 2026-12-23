package nlcron

import (
	"errors"
	"testing"
)

func TestParseTable(t *testing.T) {
	cases := []struct {
		in, cron, tz, misfire string
	}{
		{"every 15 minutes", "*/15 * * * *", "UTC", "skip"},
		{"every minute", "* * * * *", "UTC", "skip"},
		{"every 5 minutes during business hours", "*/5 9-17 * * 1,2,3,4,5", "UTC", "skip"},
		{"every 30 minutes between 9am and 5pm on weekdays", "*/30 9-16 * * 1,2,3,4,5", "UTC", "skip"},
		{"hourly", "0 * * * *", "UTC", "skip"},
		{"every hour at 15 past the hour", "15 * * * *", "UTC", "skip"},
		{"every 6 hours", "0 */6 * * *", "UTC", "skip"},
		{"every weekday at 9am IST", "0 9 * * 1,2,3,4,5", "Asia/Kolkata", "fire_once"},
		{"daily at 6:30pm in Europe/Paris", "30 18 * * *", "Europe/Paris", "fire_once"},
		{"every day at 17:45", "45 17 * * *", "UTC", "fire_once"},
		{"at 9am and 9pm every day", "0 9,21 * * *", "UTC", "fire_once"},
		{"every monday and thursday at 7pm pacific", "0 19 * * 1,4", "America/Los_Angeles", "fire_once"},
		{"monday to friday at 08:00", "0 8 * * 1,2,3,4,5", "UTC", "fire_once"},
		{"weekends at noon", "0 12 * * 0,6", "UTC", "fire_once"},
		{"on the 1st of every month at 6am", "0 6 1 * *", "UTC", "fire_once"},
		{"monthly", "0 0 1 * *", "UTC", "fire_once"},
		{"on the 1st and 15th at midnight", "0 0 1,15 * *", "UTC", "fire_once"},
		{"every year on 1st january at 00:05", "5 0 1 1 *", "UTC", "fire_once"},
		{"on the 1st of jan, apr, jul and oct at 6am", "0 6 1 1,4,7,10 *", "UTC", "fire_once"},
		{"nightly", "0 0 * * *", "UTC", "fire_once"},
		{"every morning", "0 9 * * *", "UTC", "fire_once"},
		{"every sunday at 2am utc", "0 2 * * 0", "UTC", "fire_once"},
	}
	for _, c := range cases {
		d, err := Parse(c.in, "")
		if err != nil {
			t.Errorf("%q: unexpected error %v", c.in, err)
			continue
		}
		if d.Cron != c.cron || d.Timezone != c.tz || d.Misfire != c.misfire {
			t.Errorf("%q: got (%q, %s, %s), want (%q, %s, %s)", c.in, d.Cron, d.Timezone, d.Misfire, c.cron, c.tz, c.misfire)
		}
		if d.Explanation == "" {
			t.Errorf("%q: empty explanation", c.in)
		}
	}
}

func TestDefaultTimezone(t *testing.T) {
	d, err := Parse("daily at 7am", "Asia/Tokyo")
	if err != nil || d.Timezone != "Asia/Tokyo" {
		t.Fatalf("got %+v, %v", d, err)
	}
	if len(d.Assumptions) == 0 || d.Assumptions[0] != "No timezone given; using Asia/Tokyo." {
		t.Fatalf("missing timezone assumption: %v", d.Assumptions)
	}
}

func TestUnsupportedIsExplained(t *testing.T) {
	for _, in := range []string{
		"",
		"every 10 seconds",
		"first monday of the month at 9am",
		"last day of the month",
		"every other tuesday",
		"quarterly",
		"at 9:15 and 17:30 on weekdays",
		"between 10pm and 2am every 10 minutes",
		"on the 1st and every monday",
		"whenever the moon is full",
	} {
		_, err := Parse(in, "UTC")
		var u *Unsupported
		if !errors.As(err, &u) || u.Reason == "" {
			t.Errorf("%q: want an explained refusal, got %v", in, err)
		}
	}
}

func TestEveryResultParses(t *testing.T) {
	// validate() guarantees this; the fuzz-ish sweep checks no phrase slips through.
	for _, in := range []string{"every 7 minutes", "every 5 hours", "every 3 days at 4am", "on the 31st at 1am", "every 45 minutes between 8am and 6pm"} {
		d, err := Parse(in, "UTC")
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if len(d.Assumptions) < 2 {
			t.Errorf("%q: expected the irregular-gap assumption, got %v", in, d.Assumptions)
		}
	}
}
