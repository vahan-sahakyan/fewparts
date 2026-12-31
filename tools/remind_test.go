package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func filled(what string) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"what": what})
	return raw
}

func TestRemind(t *testing.T) {
	m := &coretest.FakeMemory{}
	coretest.Tool(t, Remind{m}, core.Call{Args: filled("call mom"), Text: "remind me in 2 hours to call mom", At: time.Now(), Key: "a"})
	items, _ := m.List(t.Context(), Reminder)
	if len(items) != 1 || items[0].Text != "call mom" || time.Until(items[0].At) < 119*time.Minute {
		t.Fatalf("got %v", items)
	}
	if got := coretest.Tool(t, Reminders{m}, core.Call{}).Text; !strings.HasSuffix(got, ": call mom. Undo: /forget_1") {
		t.Errorf("got %q", got)
	}
	late, _ := Remind{m}.Run(t.Context(), core.Call{Args: filled("call mom"), Text: "remind me in 2 minutes to call mom", At: time.Now().Add(-time.Hour)})
	if !strings.Contains(late.Text, "over") {
		t.Errorf("a yes that came too late: got %q", late.Text)
	}
	made, _ := Remind{m}.Check(t.Context(), core.Call{Args: filled("water the plants"), Text: "remind me in 2 hours to call mom", At: time.Now()})
	if !strings.HasSuffix(made, ": in 2 hours to call mom") {
		t.Errorf("the model made something up: got %q, want the person's own words", made)
	}
}

func TestRememberFits(t *testing.T) {
	for text, want := range map[string]bool{
		"put it in your notes: the code is 12": true, "are you able to forget things?": false, "could you keep this: the code is 12?": true,
	} {
		if got := (Remember{}).Fits(text); got != want {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

func TestRemindFits(t *testing.T) {
	for text, want := range map[string]bool{
		"ping me in an hour": true, "wake me up at seven": true, "time flies": false, "what happens at nine?": false, "I love long mornings": false,
		"could you wake me at 7:30?": true, "can you set alarms?": false,
	} {
		if got := (Remind{}).Fits(text); got != want {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

// From the message to the reminder: the model says what, the code says when and asks if it can't, and the person says yes.
func TestRemindInConversation(t *testing.T) {
	m := &coretest.FakeMemory{}
	asked := 0
	a := &core.Agent{Memory: m, Tools: []core.Tool{Remind{m}}, Model: coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		asked++
		if len(p.Form) == 0 {
			return core.Message{Text: "Fine."}, nil
		}
		return core.Message{Text: string(filled("call mom"))}, nil
	})}
	say := func(text string) string {
		got, err := a.Reply(t.Context(), core.Input{Text: text, At: time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local), Key: text})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, step := range [][2]string{
		{"Remind me in three days to call mom", "Remind you once, on Saturday, 2 January, 14:30: call mom\nYes: /yes_1"},
		{"Remind me to call mom", when},
		{"friday", "At what time on Friday, 1 January? For example 9:00 or 18:30."},
		{"at 3", "Do you mean 03:00 or 15:00?"},
		{"the afternoon", "Remind you once, on Friday, 1 January, 15:00: call mom\nYes: /yes_2"},
		{"Remind me to call mom tomorrow", "At what time on Thursday, 31 December? For example 9:00 or 18:30."},
		{"9", "Remind you once, on Thursday, 31 December, 09:00: call mom\nYes: /yes_3"},
		{"Remind me to call mom", when},
		{"never mind", "Fine."}, // they talk about something else, and it is not asked again
		{"at 9", "Fine."},
		{"Remind me to call mom", when},
		{"/new", "A fresh start. What is in memory is still there."},
		{"at 9", "Fine."},
	} {
		if got := say(step[0]); got != step[1] {
			t.Errorf("%q: got %q, want %q", step[0], got, step[1])
		}
	}
	if items, _ := m.List(t.Context(), Reminder); len(items) != 0 {
		t.Fatal("it was set before the yes")
	}
	if asked != 8 {
		t.Errorf("the model was asked %d times, want 8: an answer to a question needs no model", asked)
	}
}

func TestRemindAfterYes(t *testing.T) {
	m := &coretest.FakeMemory{}
	a := &core.Agent{Memory: m, Tools: []core.Tool{Remind{m}}, Model: coretest.FakeModel(func(core.Prompt) (core.Message, error) {
		return core.Message{Text: string(filled("call mom"))}, nil
	})}
	a.Reply(t.Context(), core.Input{Text: "remind me to call mom", At: time.Now(), Key: "a"})
	a.Reply(t.Context(), core.Input{Text: "in an hour", At: time.Now(), Key: "b"})
	if got, _ := a.Reply(t.Context(), core.Input{Text: "yes", At: time.Now(), Key: "c"}); !strings.HasPrefix(got, "I'll remind you on ") {
		t.Errorf("got %q", got)
	}
	if items, _ := m.List(t.Context(), Reminder); len(items) != 1 {
		t.Errorf("got %v, want one", items)
	}
}

func TestDeliver(t *testing.T) {
	m := &coretest.FakeMemory{}
	now := time.Now()
	for text, at := range map[string]time.Time{"old": now.Add(-time.Hour), "now": now, "soon": now.Add(60 * time.Millisecond), "later": now.Add(time.Hour)} {
		m.Save(t.Context(), core.Item{Kind: Reminder, Text: text, At: at})
	}
	var said []string
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	Deliver(ctx, m, 5*time.Millisecond, func(_ context.Context, text string) error {
		said = append(said, strings.Split(text, "\n")[0])
		return nil
	})
	if want := []string{"Reminder: old", "Reminder: now", "Reminder: soon"}; !slices.Equal(said, want) {
		t.Errorf("said %q, want %q", said, want)
	}
	if left, _ := m.List(t.Context(), Reminder); len(left) != 1 || left[0].Text != "later" {
		t.Errorf("left: %v", left)
	}

	m.Save(t.Context(), core.Item{Kind: Reminder, Text: "again", At: now})
	Deliver(t.Context(), m, time.Hour, func(context.Context, string) error { return errors.New("stopped") })
	if left, _ := m.List(t.Context(), Reminder); len(left) != 2 {
		t.Errorf("a reminder that nobody got is gone: %v", left)
	}
}
