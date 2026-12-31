package remind

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Repeat says how often a reminder comes. Empty means once. Otherwise it is written like in a crontab:
// "30 9 * * 1-5" is 9:30 on weekdays, with minute, hour, day, month and day of the week, and "@every 2h0m0s"
// counts from the last time. Steps like */5 are not read, and a day and a day of the week both have to fit.
type Repeat string

// Next is the first time after now. last is when it was due before. It is zero if there is none.
func (r Repeat) Next(last, now time.Time) time.Time {
	if every, ok := strings.CutPrefix(string(r), "@every "); ok {
		step, err := time.ParseDuration(every)
		if err != nil || step < time.Minute {
			return time.Time{}
		}
		if days := int(step / (24 * time.Hour)); step%(24*time.Hour) == 0 { // the same time of the day, also if the clocks change
			for !last.After(now) {
				last = last.AddDate(0, 0, days)
			}
			return last
		}
		if !last.After(now) {
			last = last.Add((now.Sub(last)/step + 1) * step)
		}
		return last
	}
	f := strings.Fields(string(r))
	if len(f) != 5 {
		return time.Time{}
	}
	now = now.In(time.Local)
	for day := range 8*366 + 1 { // a 29 February can be 8 years away
		d := time.Date(now.Year(), now.Month(), now.Day()+day, 0, 0, 0, 0, time.Local)
		if !fits(f[2], d.Day()) || !fits(f[3], int(d.Month())) || !fits(f[4], int(d.Weekday())) {
			continue
		}
		for minute := range 24 * 60 {
			if fits(f[1], minute/60) && fits(f[0], minute%60) {
				if at := time.Date(d.Year(), d.Month(), d.Day(), minute/60, minute%60, 0, 0, time.Local); at.After(now) {
					return at
				}
			}
		}
	}
	return time.Time{}
}

// fits reads one field of a crontab line: *, 5, 1,4 or 1-5.
func fits(field string, n int) bool {
	if field == "*" {
		return true
	}
	for part := range strings.SplitSeq(field, ",") {
		from, to, ok := strings.Cut(part, "-")
		if !ok {
			to = from
		}
		a, err1 := strconv.Atoi(from)
		b, err2 := strconv.Atoi(to)
		if err1 == nil && err2 == nil && a <= n && n <= b {
			return true
		}
	}
	return false
}

// String says it to the person: "every Monday at 09:00".
func (r Repeat) String() string {
	if every, ok := strings.CutPrefix(string(r), "@every "); ok {
		step, _ := time.ParseDuration(every)
		for _, u := range []struct {
			name string
			long time.Duration
		}{{"week", 7 * 24 * time.Hour}, {"day", 24 * time.Hour}, {"hour", time.Hour}, {"minute", time.Minute}} {
			if n := step / u.long; n > 0 && step%u.long == 0 {
				if n == 1 {
					return "every " + u.name
				}
				return fmt.Sprintf("every %d %ss", n, u.name)
			}
		}
		return "every " + every
	}
	f := strings.Fields(string(r))
	if len(f) != 5 {
		return ""
	}
	minute, _ := strconv.Atoi(f[0])
	hour, _ := strconv.Atoi(f[1])
	date, _ := strconv.Atoi(f[2])
	month, _ := strconv.Atoi(f[3])
	when := "every day"
	switch {
	case f[3] != "*":
		when = fmt.Sprintf("every year on %d %s", date, time.Month(month))
	case f[2] != "*":
		when = fmt.Sprintf("every month on day %d", date)
	case f[4] == "1-5":
		when = "every weekday"
	case f[4] != "*":
		var names []string
		for d := range 7 {
			if day := time.Weekday((d + 1) % 7); fits(f[4], int(day)) { // Monday first
				names = append(names, day.String())
			}
		}
		when = "every " + strings.Join(names, " and ")
		if n := len(names); n > 2 {
			when = "every " + strings.Join(names[:n-1], ", ") + " and " + names[n-1]
		}
	}
	return fmt.Sprintf("%s at %02d:%02d", when, hour, minute)
}
