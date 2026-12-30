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

func filled(what, when string) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{"what": what, "when": when})
	return raw
}

func TestReadsTimes(t *testing.T) {
	now := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local) // a Wednesday
	for when, want := range map[string]string{
		"in 20 minutes":     "2026-12-30 14:50",
		"in 10 hours":       "2026-12-31 00:30",
		"in 3 days":         "2027-01-02 14:30",
		"today 18:00":       "2026-12-30 18:00",
		"Tomorrow 09:00":    "2026-12-31 09:00",
		"friday 07:15":      "2027-01-01 07:15",
		"wednesday 15:00":   "2026-12-30 15:00",
		"wednesday 14:30":   "2027-01-06 14:30",
		"14 march 10:00":    "2027-03-14 10:00",
		"31 december 9:00":  "error",
		"31 december 09:00": "2026-12-31 09:00",
		"30 february 09:00": "error",
		"today 14:00":       "error",
		"today 25:00":       "error",
		"soon":              "error",
		"":                  "error",
	} {
		_, at, err := read(core.Call{Args: filled("call mom", when), At: now})
		got := at.Format("2006-01-02 15:04")
		if err != nil {
			got = "error"
		}
		if got != want {
			t.Errorf("%q: got %s (%v), want %s", when, got, err, want)
		}
	}
	var unclear core.Unclear
	if _, _, err := read(core.Call{Args: filled("call mom", "unknown"), At: now}); !errors.As(err, &unclear) {
		t.Errorf("unknown: got %v, want a question for the person", err)
	}
}

func TestRemind(t *testing.T) {
	m := &coretest.FakeMemory{}
	coretest.Tool(t, Remind{m}, core.Call{Args: filled("call mom", "in 2 hours"), At: time.Now(), Key: "a"})
	items, _ := m.List(t.Context(), Reminder)
	if len(items) != 1 || items[0].Text != "call mom" || time.Until(items[0].At) < 119*time.Minute {
		t.Fatalf("got %v", items)
	}
	if got := coretest.Tool(t, Reminders{m}, core.Call{}).Text; !strings.HasSuffix(got, ": call mom. Undo: /forget_1") {
		t.Errorf("got %q", got)
	}
	late, _ := Remind{m}.Run(t.Context(), core.Call{Args: filled("call mom", "in 2 minutes"), At: time.Now().Add(-time.Hour)})
	if !strings.Contains(late.Text, "over") {
		t.Errorf("a yes that came too late: got %q", late.Text)
	}
}

// From the message to the reminder: the model fills in the form, gets it wrong once, and the person says yes.
func TestRemindInConversation(t *testing.T) {
	m := &coretest.FakeMemory{}
	answers := []string{string(filled("call mom", "today 00:00")), string(filled("call mom", "in 3 days"))}
	a := &core.Agent{Memory: m, Tools: []core.Tool{Remind{m}}, Model: coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		text := answers[0]
		answers = answers[1:]
		return core.Message{Text: text}, nil
	})}
	say := func(text string) string {
		got, err := a.Reply(t.Context(), core.Input{Text: text, At: time.Now(), Key: text})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := say("Remind me in three days to call mom"); !strings.HasPrefix(got, "Remind you once, on ") || !strings.HasSuffix(got, "call mom\nYes: /yes_1") {
		t.Fatalf("got %q", got)
	}
	if items, _ := m.List(t.Context(), Reminder); len(items) != 0 {
		t.Fatal("it was set before the yes")
	}
	if got := say("yes"); !strings.HasPrefix(got, "I'll remind you on ") {
		t.Errorf("got %q", got)
	}
	answers = []string{string(filled("call mom", "unknown"))}
	if got := say("Remind me to call mom"); !strings.HasPrefix(got, "When should I remind you?") {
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
