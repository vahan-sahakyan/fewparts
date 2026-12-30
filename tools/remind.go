package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Reminder is the kind of an item that is due at its time.
const Reminder = "reminder"

// Remind sets a reminder. The model writes down what and when, in one of a few forms.
// The code works out the date, and the person sees it and says yes.
type Remind struct{ Memory core.Memory }

var (
	days   = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}
	months = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}
	form   = "^(unknown|in [0-9]{1,3} (minutes|hours|days)|(today|tomorrow|" + strings.Join(days, "|") + "|[0-9]{1,2} (" + strings.Join(months, "|") + ")) [0-2][0-9]:[0-5][0-9])$"
	parts  = regexp.MustCompile(form)
)

func (Remind) About() core.About {
	return core.About{
		Name: "remind",
		What: "Remind the person of something once, at a time they name.",
		Args: json.RawMessage(`{"type":"object","properties":{"what":{"type":"string","maxLength":200},"when":{"type":"string","pattern":"` + form + `"}},"required":["what","when"]}`),
		Hint: `"when" looks like "in 20 minutes", "today 18:30", "tomorrow 09:00", "friday 07:15" or "14 march 10:00". It is "unknown" if the message names no time.`,
		Asks: true,
		Starts: []string{"remind me", "wake me", "set a reminder", "set me a reminder", "set an alarm", "set a timer",
			"հիշեցրու ինձ", "հիշեցրու", "напомни мне", "напомни"},
		Examples: []string{"I have to call the bank on Monday at ten, tell me then", "ping me in an hour", "wake me up at seven",
			"don't let me miss the meeting at three", "alert me when it is 6 in the evening"},
	}
}

func (r Remind) Check(_ context.Context, c core.Call) (string, error) {
	what, at, err := read(c)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Remind you once, on %s: %s", day(at), what), nil
}

func (r Remind) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	what, at, err := read(c)
	if err != nil || at.Before(time.Now()) { // the yes came too late
		return core.Outcome{Text: "That time is over. Ask me again.", Final: true}, nil
	}
	id, err := r.Memory.Save(ctx, core.Item{Kind: Reminder, Text: what, At: at, Key: c.Key})
	return core.Outcome{Text: fmt.Sprintf("I'll remind you on %s. All of them: /reminders. Undo: /forget_%d", day(at), id), Final: true}, err
}

// read turns the form into a time. Everything counts from when the message was written.
func read(c core.Call) (what string, at time.Time, err error) {
	var in struct{ What, When string }
	if err := json.Unmarshal(c.Args, &in); err != nil {
		return "", at, errors.New("the arguments are not JSON")
	}
	what = strings.TrimSpace(in.What)
	f := strings.Fields(strings.ToLower(in.When))
	now := c.At.In(time.Local)
	switch {
	case what == "":
		return "", at, errors.New(`"what" is empty`)
	case !parts.MatchString(strings.Join(f, " ")):
		return "", at, fmt.Errorf("%q is no time that I can read", in.When)
	case f[0] == "unknown":
		return "", at, core.Unclear("When should I remind you? Say it again with a day and a time.")
	case f[0] == "in":
		n, _ := strconv.Atoi(f[1])
		switch f[2] {
		case "minutes":
			at = now.Add(time.Duration(n) * time.Minute)
		case "hours":
			at = now.Add(time.Duration(n) * time.Hour)
		case "days":
			at = now.AddDate(0, 0, n)
		}
		return what, at, nil
	}

	clock, err := time.Parse("15:04", f[len(f)-1])
	if err != nil {
		return "", at, fmt.Errorf("%q is no time of the day", f[len(f)-1])
	}
	on := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, clock.Hour(), clock.Minute(), 0, 0, time.Local)
	}
	at = on(now.Year(), now.Month(), now.Day())
	switch weekday := slices.Index(days, f[0]); {
	case f[0] == "tomorrow":
		at = on(now.Year(), now.Month(), now.Day()+1)
	case weekday >= 0:
		at = on(now.Year(), now.Month(), now.Day()+(weekday-int(now.Weekday())+7)%7)
		if !at.After(now) {
			at = on(at.Year(), at.Month(), at.Day()+7)
		}
	case f[0] != "today":
		date, _ := strconv.Atoi(f[0])
		month := time.Month(slices.Index(months, f[1]) + 1)
		if at = on(now.Year(), month, date); !at.After(now) {
			at = on(now.Year()+1, month, date)
		}
		if at.Day() != date {
			return "", at, fmt.Errorf("there is no %s %s", f[0], f[1])
		}
	}
	if !at.After(now) {
		return "", at, fmt.Errorf("%q is already over, it is %s now", in.When, now.Format("15:04"))
	}
	return what, at, nil
}

func day(t time.Time) string { return t.Format("Monday, 2 January, 15:04") }

// Reminders lists what is still to come.
type Reminders struct{ Memory core.Memory }

func (Reminders) About() core.About {
	return core.About{Name: "reminders", What: "List the reminders that are still to come."}
}

func (Reminders) Check(context.Context, core.Call) (string, error) { return "List the reminders", nil }

func (r Reminders) Run(ctx context.Context, _ core.Call) (core.Outcome, error) {
	items, err := r.Memory.List(ctx, Reminder)
	if err != nil {
		return core.Outcome{}, err
	}
	if len(items) == 0 {
		return core.Outcome{Text: "No reminders.", Final: true}, nil
	}
	var all []string
	for _, i := range items {
		all = append(all, fmt.Sprintf("%s: %s. Undo: /forget_%d", day(i.At), i.Text, i.ID))
	}
	return core.Outcome{Text: strings.Join(all, "\n"), Final: true}, nil
}

// Deliver says every reminder when it is due, until ctx ends. One that was due while the program
// was off comes late. After a crash in the wrong moment one can come twice, but none gets lost.
func Deliver(ctx context.Context, m core.Memory, every time.Duration, say func(context.Context, string) error) {
	for {
		items, err := m.List(ctx, Reminder)
		if err != nil && ctx.Err() == nil {
			log.Print("reminders: ", err)
		}
		for _, i := range items {
			if i.At.After(time.Now()) {
				break // the rest is later still
			}
			text := "Reminder: " + i.Text
			if time.Since(i.At) > 5*time.Minute {
				text += "\n(This was due on " + day(i.At) + ".)"
			}
			if say(ctx, text) != nil {
				return
			}
			if err := m.Delete(ctx, i.ID); err != nil && !errors.Is(err, core.ErrNotFound) && ctx.Err() == nil {
				log.Print("reminders: ", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
