package remind

import (
	"testing"
	"time"
)

func TestRepeat(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris") // the clocks change there
	if err != nil {
		t.Skip(err)
	}
	old := time.Local
	time.Local = paris
	defer func() { time.Local = old }()
	at := func(s string) time.Time {
		got, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, c := range []struct {
		repeat          Repeat
		last, now, want string // want is empty if it never comes
		says            string
	}{
		{"0 9 * * *", "2026-12-30 09:00", "2026-12-30 09:00", "2026-12-31 09:00", "every day at 09:00"},
		{"0 9 * * *", "2026-12-30 09:00", "2027-01-04 11:00", "2027-01-05 09:00", "every day at 09:00"}, // off for days
		{"15 8 * * 1-5", "2027-01-01 08:15", "2027-01-01 08:16", "2027-01-04 08:15", "every weekday at 08:15"},
		{"0 7 * * 1,3,5", "2027-01-01 07:00", "2027-01-01 07:00", "2027-01-04 07:00", "every Monday, Wednesday and Friday at 07:00"},
		{"0 11 * * 0,6", "2027-01-02 11:00", "2027-01-02 11:00", "2027-01-03 11:00", "every Saturday and Sunday at 11:00"},
		{"0 10 31 * *", "2027-01-31 10:00", "2027-01-31 10:00", "2027-03-31 10:00", "every month on day 31 at 10:00"},
		{"0 9 29 2 *", "2096-02-29 09:00", "2096-02-29 09:00", "2104-02-29 09:00", "every year on 29 February at 09:00"},
		{"0 9 30 2 *", "2027-01-01 09:00", "2027-01-01 09:00", "", "every year on 30 February at 09:00"},
		{"0 9 * * *", "2027-03-27 09:00", "2027-03-27 09:00", "2027-03-28 09:00", "every day at 09:00"},  // the clocks change
		{"30 2 * * *", "2027-03-27 02:30", "2027-03-27 02:30", "2027-03-28 03:30", "every day at 02:30"}, // 2:30 is not there
		{"@every 48h0m0s", "2027-03-27 09:00", "2027-03-27 09:00", "2027-03-29 09:00", "every 2 days"},
		{"@every 336h0m0s", "2027-01-04 09:00", "2027-02-02 09:00", "2027-02-15 09:00", "every 2 weeks"},
		{"@every 2h0m0s", "2027-01-04 09:00", "2027-01-04 13:30", "2027-01-04 15:00", "every 2 hours"},
		{"@every 1h30m0s", "2027-01-04 09:00", "2027-01-04 09:00", "2027-01-04 10:30", "every 90 minutes"},
		{"@every 1s", "2027-01-04 09:00", "2027-01-04 09:00", "", "every 1s"},
		{"", "2027-01-04 09:00", "2027-01-04 09:00", "", ""},
		{"never", "2027-01-04 09:00", "2027-01-04 09:00", "", ""},
	} {
		got := c.repeat.Next(at(c.last), at(c.now))
		if want := c.want; want == "" && !got.IsZero() || want != "" && !got.Equal(at(want)) {
			t.Errorf("%q after %s: got %v, want %s", c.repeat, c.now, got, want)
		}
		if c.repeat.String() != c.says {
			t.Errorf("%q: says %q, want %q", c.repeat, c.repeat.String(), c.says)
		}
	}
}
