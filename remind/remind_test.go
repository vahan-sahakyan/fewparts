package remind_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/remind/remindtest"
)

func TestContract(t *testing.T) {
	remindtest.Store(t, &remindtest.FakeStore{})
	remindtest.Alarm(t, remind.NewTimer(), 200*time.Millisecond)
}

func TestRemind(t *testing.T) {
	s := &remindtest.FakeStore{}
	changed := 0
	tool := remind.Remind{Store: s, Changed: func() { changed++ }}
	got := coretest.Tool(t, tool, core.Call{Text: "remind me in 2 hours to call mom", At: time.Now(), Key: "a"}).Text
	all, _ := s.Reminders(t.Context())
	if len(all) != 1 || all[0].Text != "call mom" || time.Until(all[0].At) < 119*time.Minute || changed == 0 {
		t.Fatalf("got %v, and the worker heard of it %d times", all, changed)
	}
	if !strings.HasPrefix(got, "I'll remind you to") || !strings.HasSuffix(got, ": call mom\nUndo: /cancel_1") { // today or tomorrow
		t.Errorf("got %q", got)
	}
	late, _ := tool.Run(t.Context(), core.Call{Text: "remind me in 2 minutes to call mom", At: time.Now().Add(-time.Hour)})
	if !late.Unclear || !strings.Contains(late.Text, "is already over. When should I") {
		t.Errorf("a message that came too late: got %q", late.Text)
	}
	got = coretest.Tool(t, tool, core.Call{Text: "remind me every 2 hours to drink water", At: time.Now().Add(-3 * time.Hour), Key: "b"}).Text
	if !strings.HasPrefix(got, "I'll remind you every 2 hours, next to") || !strings.HasSuffix(got, ": drink water\nUndo: /cancel_2") {
		t.Errorf("one that repeats, and came late: got %q", got)
	}
	for text, want := range map[string]string{"2": "Cancelled: 2.", "9": "There is no reminder 9."} {
		if o, err := (remind.Cancel{Store: s}).Run(t.Context(), core.Call{Text: text}); err != nil || o.Text != want {
			t.Errorf("cancel %s: got %q, %v", text, o.Text, err)
		}
	}
	coretest.Tool(t, remind.Cancel{Store: s}, core.Call{Text: "1"})
	if _, err := (remind.Cancel{}).Check(t.Context(), core.Call{Text: "the lamp"}); err == nil {
		t.Error("cancel took a word")
	}
}

func TestRemindFits(t *testing.T) {
	for text, want := range map[string]bool{
		"ping me in an hour": true, "wake me up at seven": true, "time flies": false, "what happens at nine?": false, "I love long mornings": false,
		"could you wake me at 7:30?": true, "can you set alarms?": false,
	} {
		if got := (remind.Remind{}).Fits(text); got != want {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

// From the message to the reminder, and to the question whether it came. No step needs a model.
func TestRemindInConversation(t *testing.T) {
	s := &remindtest.FakeStore{}
	asked := 0
	a := &core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{remind.Remind{Store: s}, remind.List{Store: s}}, Model: coretest.FakeModel(func(core.Prompt) (core.Message, error) {
		asked++
		return core.Message{Text: "Fine."}, nil
	})}
	now := time.Now()
	at := now
	say := func(text string) string {
		got, err := a.Reply(t.Context(), core.Input{Text: text, At: at, Key: text})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := func(text, start, end string) {
		t.Helper()
		if got := say(text); !strings.HasPrefix(got, start) || !strings.HasSuffix(got, end) {
			t.Errorf("%q: got %q, want %q ... %q", text, got, start, end)
		}
	}
	third := now.AddDate(0, 0, 3)
	want("Remind me in three days to drink water", third.Format("I'll remind you on Monday, 2 January"), third.Format(", at 15:04: ")+"drink water\nUndo: /cancel_1")
	want("Remind me to call mom", "When should I remind you?", "")
	want("tomorrow", "At what time on ", "For example 9:00 or 18:30.")
	want("at 3", "Do you mean 03:00 or 15:00?", "")
	want("the afternoon", "I'll remind you tomorrow at 15:00: call mom", "/cancel_2")
	want("Remind me to call mom", "When should I remind you?", "")
	want("never mind", "Fine.", "") // they talk about something else, and it is not asked again
	want("at 9", "Fine.", "")
	want("/reminders", "Reminders still to come:\nTomorrow at 15:00: call mom. Undo: /cancel_2\n", "none in the last weeks.")

	at = now.Add(-20 * time.Minute) // the message waited, and its time is over
	want("Remind me after 2 minutes to drink a cup of water", at.Add(2*time.Minute).Format("15:04")+" is already over. When should I remind you?", "")
	at = now
	want("in 1 minute", "I'll remind you ", "drink a cup of water\nUndo: /cancel_3")
	if asked != 2 {
		t.Errorf("the model was asked %d times, want 2", asked)
	}

	want("Remind me every weekday at 8:15 to pack lunch", "I'll remind you every weekday at 08:15, next ", ": pack lunch\nUndo: /cancel_4")
	want("/reminders", "Reminders still to come:", "none in the last weeks.")

	// It comes, and leaves a trace. The one that repeats is set again.
	all, _ := s.Reminders(t.Context())
	for _, r := range all[2:] {
		r.At = time.Now().Add(-time.Second)
		s.ChangeReminder(t.Context(), r)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	remind.NewWorker(s, remind.NewTimer(), func(context.Context, string, string) (string, error) { return "", nil }).Run(ctx)
	got := say("/reminders")
	coming, came, _ := strings.Cut(got, "Reminders that came already:\n")
	if !strings.Contains(coming, "pack lunch") || strings.Contains(coming, "cup of water") || !strings.Contains(came, "pack lunch") || !strings.Contains(came, "drink a cup of water") {
		t.Errorf("got %q", got)
	}
}

// What a model writes is what the person reads. A question or a message comes without a label, and a task with one.
func TestRemindWords(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		text, when, kind, words string
		more                    []string
		after                   time.Duration
		comes, listed           string
	}{
		"a question":              {"after two minutes, ask me are you hungry?", "after two minutes", "message", "Are you hungry?", nil, 2 * time.Minute, "Are you hungry?", "Are you hungry? Undo"},
		"a message":               {"tell me in 1 minute: well done", "in 1 minute", "message", "Well done", nil, time.Minute, "Well done", "Well done. Undo"},
		"a task":                  {"remind me in an hour to call the bank", "in an hour", "task", "call the bank", nil, time.Hour, "Reminder: call the bank", "call the bank. Undo"},
		"a time that it left out": {"remind me in an hour to call the bank", "", "task", "call the bank", nil, time.Hour, "Reminder: call the bank", "call the bank. Undo"},
		"a time that came later":  {"remind me to call the bank", "", "task", "call the bank", []string{"in an hour"}, time.Hour, "Reminder: call the bank", "call the bank. Undo"},
		"no words":                {"remind me in an hour to call the bank", "in an hour", "message", " ", nil, time.Hour, "Reminder: call the bank", "call the bank. Undo"},
	} {
		s := &remindtest.FakeStore{}
		args, _ := json.Marshal(map[string]any{"when": tc.when, "kind": tc.kind, "words": tc.words, "rest": ""})
		call := core.Call{By: core.ByModel, Args: args, Text: tc.text, More: tc.more, At: now}
		if o := coretest.Tool(t, remind.Remind{Store: s}, call); !o.Enough || o.Undo != "/cancel_1" || !strings.HasPrefix(o.Text, "I'll remind you to") {
			t.Errorf("%s: got %+v", name, o)
		}
		all, _ := s.Reminders(t.Context())
		if got := all[0].At.Sub(now); got < tc.after-time.Minute || got > tc.after+time.Minute {
			t.Errorf("%s: it comes after %v, want %v", name, got, tc.after)
		}
		if o, _ := (remind.List{Store: s}).Run(t.Context(), core.Call{}); !strings.Contains(o.Text, ": "+tc.listed+": /cancel_1") {
			t.Errorf("%s: the list is %q", name, o.Text)
		}
		all[0].At = time.Now().Add(-time.Second)
		s.ChangeReminder(t.Context(), all[0])
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		came := ""
		remind.NewWorker(s, remind.NewTimer(), func(_ context.Context, _, text string) (string, error) { came += text; return "", nil }).Run(ctx)
		cancel()
		if came != tc.comes {
			t.Errorf("%s: got %q, want %q", name, came, tc.comes)
		}
	}
	both := core.Call{By: core.ByModel, Args: json.RawMessage(`{"when":"in an hour","kind":"task","words":"call the bank","rest":"is the disk full?"}`), Text: "remind me in an hour to call the bank, and is the disk full?", At: now}
	if o := coretest.Tool(t, remind.Remind{Store: &remindtest.FakeStore{}}, both); o.Enough || !strings.Contains(o.Aside, "only the rest") {
		t.Errorf("the message asks for more: got %+v", o)
	}
	never := core.Call{By: core.ByModel, Args: json.RawMessage(`{"when":"","kind":"task","words":"call the bank","rest":""}`), Text: "remind me to call the bank", At: now}
	var question core.Unclear
	if _, err := (remind.Remind{}).Check(t.Context(), never); !errors.As(err, &question) {
		t.Errorf("no time anywhere: got %v", err)
	}
}

// told collects what the person gets. While refuse says so, the person gets nothing.
type told struct {
	texts  []string
	talks  []string // where they went
	tried  map[string]int
	refuse func(text string) error
}

func (p *told) say(_ context.Context, talk, text string) (string, error) {
	if talk == "gone" {
		talk = "new"
	}
	text, _, _ = strings.Cut(text, "\n")
	text = strings.TrimPrefix(text, "Reminder: ")
	if p.tried == nil {
		p.tried = map[string]int{}
	}
	p.tried[text]++
	if p.refuse != nil {
		if err := p.refuse(text); err != nil {
			return "", err
		}
	}
	p.texts, p.talks = append(p.texts, text), append(p.talks, talk)
	return talk, nil
}

// broken is an Alarm that does not work, or never rings.
type broken struct{ err error }

func (b broken) Set(context.Context, time.Time) error { return b.err }
func (b broken) Rings() <-chan struct{}               { return nil }

func set(t *testing.T, s remind.Store, text string, at time.Time, r remind.Repeat) int64 {
	t.Helper()
	id, err := s.AddReminder(t.Context(), remind.Reminder{Text: text, At: at, Repeat: r})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func work(t *testing.T, w *remind.Worker, d time.Duration) {
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	w.Run(ctx)
}

func TestWorker(t *testing.T) {
	s, p, now := &remindtest.FakeStore{}, &told{}, time.Now()
	set(t, s, "old", now.Add(-time.Hour), "")
	set(t, s, "daily", now.Add(-3*24*time.Hour), "@every 24h0m0s") // off for three days, and it comes once
	set(t, s, "soon", now.Add(150*time.Millisecond), "")
	set(t, s, "later", now.Add(time.Hour), "")
	old := set(t, s, "over", now, "")
	s.ChangeReminder(t.Context(), remind.Reminder{ID: old, Last: now.Add(-31 * 24 * time.Hour)})
	w := remind.NewWorker(s, remind.NewTimer(), p.say)
	go func() { // while it waits for the next one, a sooner one gets set
		time.Sleep(50 * time.Millisecond)
		s.AddReminder(context.Background(), remind.Reminder{Text: "sooner", At: now.Add(100 * time.Millisecond)})
		w.Changed()
	}()
	work(t, w, 300*time.Millisecond)
	if want := []string{"old", "daily", "sooner", "soon"}; !slices.Equal(p.texts, want) {
		t.Errorf("said %q, want %q", p.texts, want)
	}
	all, _ := s.Reminders(t.Context())
	if len(all) != 5 {
		t.Errorf("an old trace is still there: %v", all)
	}
	for _, r := range all {
		if r.Text == "daily" && (!r.At.After(now) || r.At.After(now.Add(25*time.Hour))) || r.Text == "old" && (!r.At.IsZero() || r.Last.IsZero()) {
			t.Errorf("afterwards: %+v", r)
		}
	}
}

// A reminder comes back to where it was set. If that is gone, the next one goes where this one went.
func TestComesBack(t *testing.T) {
	s, p, at := &remindtest.FakeStore{}, &told{}, time.Now().Add(-time.Minute)
	coretest.Tool(t, remind.Remind{Store: s}, core.Call{Text: "remind me in 5 minutes to water the fern", At: time.Now(), Talk: "garden"})
	for _, r := range []remind.Reminder{{Text: "one", At: at, Talk: "garden"}, {Text: "two", At: at.Add(time.Second), Repeat: "@every 24h0m0s", Talk: "gone"}} {
		s.AddReminder(t.Context(), r)
	}
	work(t, remind.NewWorker(s, remind.NewTimer(), p.say), 50*time.Millisecond)
	if !slices.Equal(p.talks, []string{"garden", "new"}) {
		t.Errorf("they went to %q", p.talks)
	}
	all, _ := s.Reminders(t.Context())
	if all[0].Talk != "garden" || all[len(all)-1].Talk != "new" {
		t.Errorf("afterwards: %+v", all)
	}
}

// The safety net: without an alarm that works, a reminder comes a little late, and the log stays short.
func TestAlarmFails(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	for _, alarm := range []remind.Alarm{broken{}, broken{errors.New("no timers today")}} {
		s, p := &remindtest.FakeStore{}, &told{}
		set(t, s, "tea", time.Now().Add(30*time.Millisecond), "")
		w := remind.NewWorker(s, alarm, p.say)
		w.Look = 20 * time.Millisecond
		work(t, w, 200*time.Millisecond)
		if !slices.Equal(p.texts, []string{"tea"}) {
			t.Errorf("%v: said %q", alarm, p.texts)
		}
	}
	if n := strings.Count(logged.String(), "no timers today"); n != 1 {
		t.Errorf("%d lines in the log, want 1:\n%s", n, logged.String())
	}
}

// One that is refused stays set and doesn't hold up the others.
func TestRefused(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	s, now := &remindtest.FakeStore{}, time.Now()
	p := &told{refuse: func(text string) error {
		if text == "refused" {
			return errors.New("403 blocked")
		}
		return nil
	}}
	set(t, s, "refused", now.Add(-time.Minute), "")
	set(t, s, "fine", now, "")
	w := remind.NewWorker(s, remind.NewTimer(), p.say)
	w.Look = 5 * time.Millisecond
	work(t, w, 100*time.Millisecond)
	if !slices.Equal(p.texts, []string{"fine"}) || p.tried["refused"] != 1 || strings.Count(logged.String(), "403 blocked") != 1 {
		t.Errorf("said %q, tried %v, logged %q", p.texts, p.tried, logged.String())
	}
	list := coretest.Tool(t, remind.List{Store: s}, core.Call{}).Text
	if coming, came, _ := strings.Cut(list, "Reminders that came already:"); !strings.Contains(coming, "but I couldn't reach you yet: refused") || strings.Contains(came, "refused") || !strings.Contains(came, "fine") {
		t.Errorf("while it is refused, the answer is %q", list)
	}
	p.refuse = nil // and after a restart it is tried at once
	work(t, remind.NewWorker(s, remind.NewTimer(), p.say), 50*time.Millisecond)
	if !slices.Equal(p.texts, []string{"fine", "refused"}) {
		t.Errorf("then it said %q", p.texts)
	}
}

// If the store fails after a reminder came, it must not come over and over.
func TestOnce(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	s, p := &remindtest.FakeStore{}, &told{}
	set(t, s, "once", time.Now(), "")
	s.Err = errors.New("the disk is full")
	w := remind.NewWorker(s, remind.NewTimer(), p.say)
	w.Look = 5 * time.Millisecond
	work(t, w, 100*time.Millisecond)
	if len(p.texts) != 1 {
		t.Errorf("said %q", p.texts)
	}
}

// A time that can mean two things comes with both, and the one that the person takes is understood.
func TestTwoTimes(t *testing.T) {
	s := &remindtest.FakeStore{}
	a := &core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{remind.Remind{Store: s}}}
	asks, err := a.Answer(t.Context(), core.Input{Text: "Remind me tomorrow at 3 to call mom", At: time.Now()})
	if err != nil || len(asks.Choices) != 2 || asks.Choices[1].Label != "15:00" {
		t.Fatalf("got %+v, %v", asks, err)
	}
	set, err := a.Answer(t.Context(), core.Input{Text: asks.Choices[1].Text, To: asks.Choices[1].To, At: time.Now()})
	if err != nil || set.Short() != "I'll remind you tomorrow at 15:00: call mom" || len(set.Choices) != 1 || set.Choices[0].Text != "/cancel_1" {
		t.Errorf("got %+v, %v", set, err)
	}
}
