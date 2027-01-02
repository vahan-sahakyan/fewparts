// Package remind is all about reminders: reading when and how often from what a person writes,
// setting them, and saying them on time. It needs a Store to keep them and an Alarm to wake up.
package remind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Reminder is one thing to say to the person, once or again and again.
type Reminder struct {
	ID     int64
	Text   string
	Plain  bool      // the Text is a question or a message, and comes as it is. Otherwise it is something to do, and comes as a reminder of that
	At     time.Time // when it comes next. Zero: it is over
	Repeat Repeat
	Last   time.Time // when the person got it last. Zero: not yet
	Talk   string    // the conversation that it was set in, and comes back to. See core.Input
	Key    string    // optional. The same Key again adds nothing new
}

// Store is where reminders live. Every implementation must pass remindtest.Store.
type Store interface {
	AddReminder(ctx context.Context, r Reminder) (int64, error) // a known Key: the ID it already has
	Reminders(ctx context.Context) ([]Reminder, error)          // all of them, the ones that are over included
	ChangeReminder(ctx context.Context, r Reminder) error       // At, Repeat, Last and Talk. core.ErrNotFound if it is gone
	DeleteReminder(ctx context.Context, id int64) error         // core.ErrNotFound if it is not there
}

// Remind sets a reminder. No model is needed: the time and what it is about are in the person's own words.
type Remind struct {
	Store   Store
	Changed func() // tells Worker to look again. It may be nil
}

func (Remind) About() core.About {
	return core.About{
		Name: "remind",
		Does: core.Adds,
		What: "Remind the person of something at a time they name, once or every day, week or month.",
		Args: json.RawMessage(`{"type":"object","properties":{` +
			`"when":{"type":"string","description":"The time in the person's words, like: in two hours, tomorrow at 9, every weekday at 8:15. Empty if they named none"},` +
			`"kind":{"type":"string","enum":["task","message"],"description":"task: something the person has to do. message: a question for the person, or words that you should say to them"},` +
			`"words":{"type":"string","description":"What the person reads when the time comes, without the time. For a task, only what to do, like: call mom. For a message, the finished words, spoken to the person, with spelling and punctuation put right. So \"ask me if I slept well\" becomes: Did you sleep well?"},` +
			`"rest":{"type":"string","description":"What else this message asks for, apart from reminders, like a question about another thing. Empty if it asks for nothing else"}},` +
			`"required":["when","kind","words","rest"]}`),
		Starts: []string{"remind me", "wake me up", "wake me", "set a reminder", "set me a reminder", "set an alarm", "set a timer",
			"հիշեցրու ինձ", "հիշեցրու", "напомни мне", "напомни"},
		Examples: []string{"I have to call the bank on Monday at ten, tell me then", "ping me in an hour", "wake me up at seven",
			"don't let me miss the meeting at three", "alert me when it is 6 in the evening",
			"let me know at five that the shop closes", "get me up tomorrow at half past seven"},
		Others: []string{"the film starts at eight", "we met at noon yesterday", "I woke up at six", "tomorrow will be a long day", "how do alarms work?",
			"the party last night was boring", "I have to get up early tomorrow, I hate it"},
		Offer: "Should I set a reminder for that?",
		Verbs: []string{"remind", "reminding", "set", "schedule", "scheduled", "alert", "wake"},
	}
}

// Fits is about messages that nobody asked a tool for by name: one for a reminder names a time.
func (Remind) Fits(text string) bool {
	return (!core.IsQuestion(text) || core.Polite(text)) && Timed(text)
}

func (Remind) Check(_ context.Context, c core.Call) (string, error) {
	r, err := read(c)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Remind you %s: %s", r.when(c.At), r.Text), nil
}

func (r Remind) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	n, err := read(c)
	if err != nil {
		return core.Outcome{Text: err.Error(), Final: true, Unclear: true}, nil
	}
	if now := time.Now(); !n.At.After(now) { // the message or a yes came late
		if n.Repeat == "" {
			return core.Outcome{Text: n.At.Format("15:04") + " is already over. " + when, Final: true, Unclear: true}, nil
		}
		n.At = n.Repeat.Next(n.At, now)
	}
	n.Key, n.Talk = c.Key, c.Talk
	id, err := r.Store.AddReminder(ctx, n)
	if err == nil && r.Changed != nil {
		r.Changed()
	}
	undo := fmt.Sprintf("/cancel_%d", id)
	o := core.Outcome{Text: fmt.Sprintf("I'll remind you %s: %s\nUndo: %s", n.when(time.Now()), n.Text, undo), Final: true, Undo: undo}
	if rest := fields(c).Rest; rest != nil {
		if o.Enough = strings.TrimSpace(*rest) == ""; !o.Enough {
			o.Aside = "The person knows about the reminder now, so leave it out. Answer only the rest of their message."
		}
	}
	return o, err
}

// args is what a model fills in. The time stays in the person's words, because code reads that better.
type args struct {
	When, Kind, Words string
	Rest              *string // nil if the model left it out
}

func fields(c core.Call) (a args) {
	if c.By == core.ByModel {
		json.Unmarshal(c.Args, &a) // they fit About.Args
	}
	return a
}

// read counts from when the message was written.
func read(c core.Call) (r Reminder, err error) {
	if a := fields(c); strings.TrimSpace(a.Words) != "" {
		if r.Text, r.Plain = strings.TrimSpace(a.Words), a.Kind == "message"; utf8.RuneCountInString(r.Text) > core.MaxText {
			return r, core.ErrTooLong
		}
		if r.At, r.Repeat, err = When(c.At, a.When, c.More...); err != nil { // the model may have left out a part of the time
			if at, repeat, own := When(c.At, c.Text, c.More...); own == nil {
				return Reminder{Text: r.Text, Plain: r.Plain, At: at, Repeat: repeat}, nil
			}
		}
		return r, err
	}
	if strings.TrimSpace(c.Text) == "" {
		return r, core.ErrEmpty
	}
	if r.Text = What(c.Text); utf8.RuneCountInString(r.Text) > core.MaxText {
		return r, core.ErrTooLong
	}
	r.At, r.Repeat, err = When(c.At, c.Text, c.More...)
	return r, err
}

// when says when a reminder comes: "tomorrow at 09:00", or "every weekday at 09:00, first tomorrow at 09:00".
func (r Reminder) when(now time.Time) string {
	if r.Repeat == "" {
		return day(r.At, now)
	}
	return r.Repeat.String() + ", next " + day(r.At, now)
}

// day says when something is, as short as is clear.
func day(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	switch midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local); {
	case t.Before(midnight.AddDate(0, 0, -1)), !t.Before(midnight.AddDate(0, 0, 300)):
		return t.Format("on Monday, 2 January 2006, at 15:04")
	case t.Before(midnight):
		return t.Format("yesterday at 15:04")
	case t.Before(midnight.AddDate(0, 0, 1)):
		return t.Format("today at 15:04")
	case t.Before(midnight.AddDate(0, 0, 2)):
		return t.Format("tomorrow at 15:04")
	}
	return t.Format("on Monday, 2 January, at 15:04")
}

// List shows what is still to come and what the person got. It knows, and a model would guess.
type List struct{ Store Store }

func (List) About() core.About {
	return core.About{Name: "reminders", Does: core.Looks, What: "List the reminders: those still to come, and those that the person already got.",
		Examples: []string{"which reminders do I have?", "have you reminded me already?", "is my reminder set?", "what did you want to remind me of?",
			"when will you remind me?", "did my reminder go off?", "show me my reminders"},
		Others: []string{"what is a reminder?", "you remind me of my brother", "do you remember me?"},
		Offer:  "Should I look at your reminders?",
		Verbs:  []string{"reminded"},
	}
}

func (List) Check(context.Context, core.Call) (string, error) { return "List the reminders", nil }

const lastReminded = 5

func (l List) Run(ctx context.Context, _ core.Call) (core.Outcome, error) {
	all, err := l.Store.Reminders(ctx)
	if err != nil {
		return core.Outcome{}, err
	}
	now, text := time.Now(), ""
	slices.SortStableFunc(all, func(a, b Reminder) int { return a.At.Compare(b.At) })
	for _, r := range all {
		late := ""
		if !r.At.After(now) {
			late = ", but I couldn't reach you yet"
		}
		if !r.At.IsZero() {
			text += fmt.Sprintf("\n%s%s: %s Undo: /cancel_%d", capital(r.when(now)), late, ended(r.Text), r.ID)
		}
	}
	if text == "" {
		text = "No reminders are set."
	} else {
		text = "Reminders still to come:" + text
	}
	slices.SortStableFunc(all, func(a, b Reminder) int { return b.Last.Compare(a.Last) }) // the last one first
	if len(all) == 0 || all[0].Last.IsZero() {
		return core.Outcome{Text: text + "\n\nReminders that came already: none in the last weeks.", Final: true}, nil
	}
	text += "\n\nReminders that came already:"
	for _, r := range all[:min(len(all), lastReminded)] {
		if !r.Last.IsZero() {
			text += fmt.Sprintf("\n%s: %s", capital(day(r.Last, now)), r.Text)
		}
	}
	return core.Outcome{Text: text, Final: true}, nil
}

// ended puts a full stop behind a text, if it has no end of its own.
func ended(text string) string {
	if strings.ContainsAny(text[max(0, len(text)-1):], ".!?") {
		return text
	}
	return text + "."
}

func capital(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

// Cancel takes a reminder away. The person has to name it by its number.
type Cancel struct{ Store Store }

func (Cancel) About() core.About {
	return core.About{Name: "cancel", What: "Take a reminder away by its number, like /cancel 12.",
		Args:  json.RawMessage(`{"type":"object","properties":{"number":{"type":"integer","description":"The number of the reminder, from reminders"}},"required":["number"]}`),
		Verbs: []string{"cancelled", "canceled"}}
}

func (k Cancel) Check(ctx context.Context, c core.Call) (string, error) {
	id, err := number(c)
	if err != nil {
		return "", errors.New("put the number after it, like this: /cancel 12")
	}
	if c.By == core.ByName {
		return fmt.Sprintf("Cancel %d", id), nil
	}
	all, err := k.Store.Reminders(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range all {
		if r.ID == id {
			return fmt.Sprintf("This reminder would be cancelled: %s", r.Text), nil
		}
	}
	return "", fmt.Errorf("there is no reminder %d. Look with reminders", id)
}

// number reads which reminder is meant, from the model or from behind the slash.
func number(c core.Call) (int64, error) {
	if c.By == core.ByModel {
		var args struct{ Number int64 }
		err := json.Unmarshal(c.Args, &args)
		return args.Number, err
	}
	return strconv.ParseInt(c.Text, 10, 64)
}

func (k Cancel) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	id, _ := number(c)
	err := k.Store.DeleteReminder(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		return core.Outcome{Text: fmt.Sprintf("There is no reminder %d.", id), Final: true}, nil
	}
	return core.Outcome{Text: fmt.Sprintf("Cancelled: %d.", id), Final: true}, err
}
