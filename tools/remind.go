package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Reminder is the kind of an item that is due at its time.
const Reminder = "reminder"

// Remind sets a reminder. The code reads the time from the person's own words, the model writes down
// only what it is about, and the person sees both and says yes.
type Remind struct{ Memory core.Memory }

func (Remind) About() core.About {
	return core.About{
		Name: "remind",
		What: "Remind the person of something once, at a time they name.",
		Args: json.RawMessage(`{"type":"object","properties":{"what":{"type":"string","maxLength":200}},"required":["what"]}`),
		Hint: `"what" is the thing to do or to think of, in the words of the message. Leave out when.`,
		Asks: true,
		Starts: []string{"remind me", "wake me", "set a reminder", "set me a reminder", "set an alarm", "set a timer",
			"հիշեցրու ինձ", "հիշեցրու", "напомни мне", "напомни"},
		Examples: []string{"I have to call the bank on Monday at ten, tell me then", "ping me in an hour", "wake me up at seven",
			"don't let me miss the meeting at three", "alert me when it is 6 in the evening",
			"let me know at five that the shop closes"},
		Others: []string{"the film starts at eight", "we met at noon yesterday", "I woke up at six", "tomorrow will be a long day", "how do alarms work?"},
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

// Fits is about messages that nobody asked a tool for by name: one for a reminder names a time.
func (Remind) Fits(text string) bool {
	return (!core.IsQuestion(text) || core.Polite(text)) && Timed(text)
}

// read counts from when the message was written.
func read(c core.Call) (what string, at time.Time, err error) {
	var in struct{ What string }
	if err := json.Unmarshal(c.Args, &in); err != nil {
		return "", at, errors.New("the arguments are not JSON")
	}
	if what = strings.TrimSpace(in.What); what == "" {
		return "", at, errors.New(`"what" is empty`)
	}
	text := strings.TrimSpace(c.Text)
	if rest, ok := core.After(text, Remind{}.About().Starts); ok {
		text = rest
	}
	if !shares(what, text) { // the model made it up, or copied it from somewhere
		what = text
	}
	at, err = When(c.At, c.Text, c.More...)
	return what, at, err
}

// shares says whether two texts have a word in common, or the beginning of one.
func shares(a, b string) bool {
	for _, x := range core.Words(a) {
		for _, y := range core.Words(b) {
			x, y := []rune(x), []rune(y)
			if n := min(len(x), len(y), 4); string(x[:n]) == string(y[:n]) && (n >= 3 || len(x) == len(y)) {
				return true
			}
		}
	}
	return false
}

func day(t time.Time) string {
	if time.Until(t) > 300*24*time.Hour {
		return t.Format("Monday, 2 January 2006, 15:04")
	}
	return t.Format("Monday, 2 January, 15:04")
}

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
