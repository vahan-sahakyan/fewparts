package remind

import (
	_ "embed"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

//go:embed testdata/times.txt
var times string

func TestWhen(t *testing.T) {
	now := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local) // a Wednesday
	right, all := 0, 0
	for line := range strings.Lines(times) {
		text, want, ok := strings.Cut(strings.TrimSpace(line), " | ")
		if !ok {
			continue
		}
		all++
		at, _, err := When(now, text)
		got := at.Format("2006-01-02 15:04")
		var question core.Unclear
		if errors.As(err, &question) {
			got = "ask"
		}
		if got != want {
			t.Errorf("%q: got %s (%v), want %s", text, got, err, want)
			continue
		}
		right++
	}
	t.Logf("%d of %d", right, all)
}

//go:embed testdata/repeats.txt
var repeats string

func TestRepeats(t *testing.T) {
	now := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local) // a Wednesday
	right, all := 0, 0
	for line := range strings.Lines(repeats) {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) < 4 || strings.HasPrefix(line, "#") {
			continue
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		all++
		at, r, err := When(now, f[0])
		var question core.Unclear
		if errors.As(err, &question) != (f[1] == "ask") {
			t.Errorf("%q: got %q %v, %v", f[0], r, at, err)
			continue
		}
		if err != nil {
			t.Logf("%q: %v", f[0], err)
			right++
			continue
		}
		if got := at.Format("2006-01-02 15:04"); string(r) != f[1] || got != f[2] || What(f[0]) != f[3] {
			t.Errorf("%q:\n got %q, %s, %q\nwant %q, %s, %q", f[0], r, got, What(f[0]), f[1], f[2], f[3])
			continue
		}
		right++
	}
	t.Logf("%d of %d", right, all)
}

// One question after the other, until everything is clear.
func TestRepeatAnswers(t *testing.T) {
	now := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local)
	for _, c := range []struct {
		said []string
		want string
	}{
		{[]string{"remind me every day to stretch", "at 9"}, "0 9 * * * 2026-12-31 09:00"},
		{[]string{"remind me every day at 3 to call", "the afternoon"}, "0 15 * * * 2026-12-30 15:00"},
		{[]string{"remind me every month to pay the rent", "on the 5th at 10:00"}, "0 10 5 * * 2027-01-05 10:00"},
		{[]string{"remind me every month to pay the rent", "the 5th", "10:00"}, "0 10 5 * * 2027-01-05 10:00"},
		{[]string{"remind me every year about the anniversary", "14 march", "at 9:00"}, "0 9 14 3 * 2027-03-14 09:00"},
		{[]string{"remind me to stretch", "every day at 9:00"}, "0 9 * * * 2026-12-31 09:00"},
		{[]string{"remind me every day at 9:00 until friday to stretch", "every day at 9:00"}, "0 9 * * * 2026-12-31 09:00"},
		{[]string{"remind me tomorrow to stretch", "at 9:00"}, " 2026-12-31 09:00"},
	} {
		for n := 1; n < len(c.said); n++ {
			if _, _, err := When(now, c.said[0], c.said[1:n]...); err == nil {
				t.Errorf("%q: no question", c.said[:n])
			}
		}
		at, r, err := When(now, c.said[0], c.said[1:]...)
		if got := string(r) + " " + at.Format("2006-01-02 15:04"); err != nil || got != c.want {
			t.Errorf("%q: got %q, %v, want %q", c.said, got, err, c.want)
		}
	}
}

func TestDay(t *testing.T) {
	now := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local)
	for want, at := range map[string]time.Time{
		"today at 23:59":                        time.Date(2026, 12, 30, 23, 59, 0, 0, time.Local),
		"tomorrow at 00:00":                     time.Date(2026, 12, 31, 0, 0, 0, 0, time.Local),
		"yesterday at 09:00":                    time.Date(2026, 12, 29, 9, 0, 0, 0, time.Local),
		"on Friday, 1 January, at 09:00":        time.Date(2027, 1, 1, 9, 0, 0, 0, time.Local),
		"on Saturday, 1 January 2028, at 12:00": time.Date(2028, 1, 1, 12, 0, 0, 0, time.Local),
	} {
		if got := day(at, now); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

//go:embed testdata/whats.txt
var whats string

func TestWhat(t *testing.T) {
	right, all := 0, 0
	for line := range strings.Lines(whats) {
		text, want, _ := strings.Cut(strings.TrimSpace(line), " | ")
		all++
		if got := What(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
			continue
		}
		right++
	}
	t.Logf("%d of %d", right, all)
}
