package tools

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

const (
	Reminder = "reminder" // the kind of an item that is due at its time
	Reminded = "reminded" // and what it becomes when the person got it
)

// Remind sets a reminder. No model is needed: the time and what it is about are in the person's own words.
type Remind struct{ Memory core.Memory }

func (Remind) About() core.About {
	return core.About{
		Name: "remind",
		What: "Remind the person of something once, at a time they name.",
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
	what, at, err := read(c)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Remind you %s: %s", day(at, c.At), what), nil
}

func (r Remind) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	what, at, err := read(c)
	if err != nil {
		return core.Outcome{Text: err.Error(), Final: true, Unclear: true}, nil
	}
	if !at.After(time.Now()) { // the message or a yes came late
		return core.Outcome{Text: at.Format("15:04") + " is already over. " + when, Final: true, Unclear: true}, nil
	}
	id, err := r.Memory.Save(ctx, core.Item{Kind: Reminder, Text: what, At: at, Key: c.Key})
	return core.Outcome{Text: fmt.Sprintf("I'll remind you %s: %s\nUndo: /forget_%d", day(at, time.Now()), what, id), Final: true}, err
}

// read counts from when the message was written.
func read(c core.Call) (what string, at time.Time, err error) {
	if strings.TrimSpace(c.Text) == "" {
		return "", at, core.ErrEmpty
	}
	if what = What(c.Text); utf8.RuneCountInString(what) > core.MaxText {
		return "", at, core.ErrTooLong
	}
	at, err = When(c.At, c.Text, c.More...)
	return what, at, err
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

// Reminders lists what is still to come and what the person got. It knows, and a model would guess.
type Reminders struct{ Memory core.Memory }

func (Reminders) About() core.About {
	return core.About{Name: "reminders", What: "List the reminders: those still to come, and those that the person already got.",
		Examples: []string{"which reminders do I have?", "have you reminded me already?", "is my reminder set?", "what did you want to remind me of?",
			"when will you remind me?", "did my reminder go off?", "show me my reminders"},
		Others: []string{"what is a reminder?", "you remind me of my brother", "do you remember me?"},
		Offer:  "Should I look at your reminders?",
		Verbs:  []string{"reminded"},
	}
}

func (Reminders) Check(context.Context, core.Call) (string, error) { return "List the reminders", nil }

const lastReminded = 5

func (r Reminders) Run(ctx context.Context, _ core.Call) (core.Outcome, error) {
	coming, err := r.Memory.List(ctx, Reminder)
	if err != nil {
		return core.Outcome{}, err
	}
	got, err := r.Memory.List(ctx, Reminded)
	if err != nil {
		return core.Outcome{}, err
	}
	now, text := time.Now(), "No reminders are set."
	if len(coming) > 0 {
		text = "Still to come:"
	}
	for _, i := range coming {
		late := ""
		if !i.At.After(now) {
			late = ", but I couldn't reach you yet"
		}
		text += fmt.Sprintf("\n%s%s: %s. Undo: /forget_%d", capital(day(i.At, now)), late, i.Text, i.ID)
	}
	if len(got) == 0 {
		return core.Outcome{Text: text + "\n\nI haven't reminded you of anything in the last weeks.", Final: true}, nil
	}
	text += "\n\nI reminded you:"
	for n := range min(len(got), lastReminded) { // the last one first
		i := got[len(got)-1-n]
		text += fmt.Sprintf("\n%s: %s", capital(day(i.At, now)), i.Text)
	}
	return core.Outcome{Text: text, Final: true}, nil
}

func capital(text string) string { return strings.ToUpper(text[:1]) + text[1:] }

// try is what Deliver knows about a reminder that is due and still in memory.
type try struct {
	got  bool // the person has it, and only the trace is missing
	wait time.Duration
	next time.Time
}

// Deliver says every reminder when it is due, until ctx ends. One that was due while the program
// was off comes late. After a crash in the wrong moment one can come twice, but none gets lost.
// It counts as delivered only if say returns no error. Otherwise it stays, and gets tried again,
// at first after every, and then less and less often.
func Deliver(ctx context.Context, m core.Memory, every time.Duration, say func(context.Context, string) error) {
	tries := map[int64]try{}
	for {
		items, err := m.List(ctx, Reminder)
		if err != nil && ctx.Err() == nil {
			log.Print("reminders: ", err)
		}
		if err == nil { // one that the person deleted is done
			there := func(id int64) bool { return slices.ContainsFunc(items, func(i core.Item) bool { return i.ID == id }) }
			maps.DeleteFunc(tries, func(id int64, _ try) bool { return !there(id) })
		}
		for _, i := range items {
			if i.At.After(time.Now()) {
				break // the rest is later still
			}
			last := tries[i.ID]
			if time.Now().Before(last.next) {
				continue
			}
			if !last.got {
				text := "Reminder: " + i.Text
				if time.Since(i.At) > 5*time.Minute {
					text += "\n(This was due " + day(i.At, time.Now()) + ".)"
				}
				err = say(ctx, text)
				last.got = err == nil
			}
			if last.got {
				err = remindedOf(ctx, m, i)
			}
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				delete(tries, i.ID)
				continue
			}
			if last.wait == 0 { // once is enough for the log
				log.Printf("reminder %d has to wait: %v", i.ID, err)
			}
			last.wait = min(max(every, 2*last.wait), 60*every)
			last.next = time.Now().Add(last.wait)
			tries[i.ID] = last
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

const keepReminded = 30 * 24 * time.Hour

// remindedOf keeps a trace of a reminder that the person got, so that the program can tell. Old traces go.
func remindedOf(ctx context.Context, m core.Memory, i core.Item) error {
	trace := core.Item{Kind: Reminded, Text: i.Text, At: time.Now(), Key: fmt.Sprintf("reminded:%d", i.ID)}
	if _, err := m.Save(ctx, trace); err != nil {
		return err // and it comes again, which is better than a wrong "no"
	}
	if err := m.Delete(ctx, i.ID); err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	old, err := m.List(ctx, Reminded)
	for _, o := range old {
		if time.Since(o.At) > keepReminded && err == nil {
			err = m.Delete(ctx, o.ID)
		}
	}
	return err
}
