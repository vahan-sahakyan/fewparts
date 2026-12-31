package tools

import (
	"bytes"
	"context"
	_ "embed"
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
)

func TestRemind(t *testing.T) {
	m := &coretest.FakeMemory{}
	got := coretest.Tool(t, Remind{m}, core.Call{Text: "remind me in 2 hours to call mom", At: time.Now(), Key: "a"}).Text
	items, _ := m.List(t.Context(), Reminder)
	if len(items) != 1 || items[0].Text != "call mom" || time.Until(items[0].At) < 119*time.Minute {
		t.Fatalf("got %v", items)
	}
	if !strings.HasPrefix(got, "I'll remind you to") || !strings.HasSuffix(got, ": call mom\nUndo: /forget_1") { // today or tomorrow
		t.Errorf("got %q", got)
	}
	late, _ := Remind{m}.Run(t.Context(), core.Call{Text: "remind me in 2 minutes to call mom", At: time.Now().Add(-time.Hour)})
	if !late.Unclear || !strings.Contains(late.Text, "is already over. When should I") {
		t.Errorf("a message that came too late: got %q", late.Text)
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

// From the message to the reminder, and to the question whether it came. No step needs a model.
func TestRemindInConversation(t *testing.T) {
	m := &coretest.FakeMemory{}
	asked := 0
	a := &core.Agent{Memory: m, Tools: []core.Tool{Remind{m}, Reminders{m}}, Model: coretest.FakeModel(func(core.Prompt) (core.Message, error) {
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
	want("Remind me in three days to drink water", third.Format("I'll remind you on Monday, 2 January"), third.Format(", at 15:04: ")+"drink water\nUndo: /forget_1")
	want("Remind me to call mom", when, "")
	want("tomorrow", "At what time on ", "For example 9:00 or 18:30.")
	want("at 3", "Do you mean 03:00 or 15:00?", "")
	want("the afternoon", "I'll remind you tomorrow at 15:00: call mom", "/forget_2")
	want("Remind me to call mom", when, "")
	want("never mind", "Fine.", "") // they talk about something else, and it is not asked again
	want("at 9", "Fine.", "")
	want("/reminders", "Still to come:\nTomorrow at 15:00: call mom. Undo: /forget_2\n", "in the last weeks.")

	at = now.Add(-20 * time.Minute) // the message waited, and its time is over
	want("Remind me after 2 minutes to drink a cup of water", at.Add(2*time.Minute).Format("15:04")+" is already over. When should I remind you?", "")
	at = now
	want("in 1 minute", "I'll remind you ", "drink a cup of water\nUndo: /forget_3")
	if asked != 2 {
		t.Errorf("the model was asked %d times, want 2", asked)
	}

	// It comes, and leaves a trace.
	m.Delete(t.Context(), 3)
	m.Save(t.Context(), core.Item{Kind: Reminder, Text: "drink a cup of water", At: time.Now(), Key: "due"})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	Deliver(ctx, m, 5*time.Millisecond, func(context.Context, string) error { return nil })
	want("/reminders", "Still to come:", "I reminded you:\n"+capital(day(time.Now(), time.Now()))+": drink a cup of water")
}

func TestOldTracesGo(t *testing.T) {
	m := &coretest.FakeMemory{}
	m.Save(t.Context(), core.Item{Kind: Reminded, Text: "old", At: time.Now().Add(-31 * 24 * time.Hour)})
	m.Save(t.Context(), core.Item{Kind: Reminded, Text: "young", At: time.Now().Add(-24 * time.Hour)})
	id, _ := m.Save(t.Context(), core.Item{Kind: Reminder, Text: "now", At: time.Now()})
	if err := remindedOf(t.Context(), m, core.Item{ID: id, Text: "now"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.List(t.Context(), Reminded); len(got) != 2 || got[0].Text != "young" || got[1].Text != "now" {
		t.Errorf("got %v", got)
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
}

// One that is refused stays set and is tried again. It doesn't hold up the others, and the log stays short.
func TestDeliverRefused(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	m := &coretest.FakeMemory{}
	now := time.Now()
	m.Save(t.Context(), core.Item{Kind: Reminder, Text: "refused", At: now.Add(-time.Minute)})
	m.Save(t.Context(), core.Item{Kind: Reminder, Text: "fine", At: now})
	m.Save(t.Context(), core.Item{Kind: Reminder, Text: "deleted", At: now.Add(-time.Hour)})
	tried, works := map[string]int{}, false
	run := func(d time.Duration) {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		Deliver(ctx, m, 2*time.Millisecond, func(_ context.Context, text string) error {
			for _, word := range []string{"refused", "fine", "deleted"} {
				if strings.Contains(text, word) {
					tried[word]++
					if word == "deleted" && tried[word] == 2 {
						m.Delete(t.Context(), 3)
					}
					if word != "fine" && !works {
						return errors.New("403 blocked")
					}
				}
			}
			return nil
		})
	}
	run(200 * time.Millisecond)
	if tried["fine"] != 1 || tried["refused"] < 3 || tried["refused"] > 9 || tried["deleted"] != 2 {
		t.Errorf("tried %v", tried)
	}
	if n := strings.Count(logged.String(), "403 blocked"); n != 2 {
		t.Errorf("%d lines in the log, want one for each of the two:\n%s", n, logged.String())
	}
	list := coretest.Tool(t, Reminders{m}, core.Call{}).Text
	if coming, got, _ := strings.Cut(list, "I reminded you:"); !strings.Contains(coming, "but I couldn't reach you yet: refused") || strings.Contains(got, "refused") || !strings.Contains(got, "fine") {
		t.Errorf("while it is refused, the answer is %q", list)
	}
	works = true
	run(50 * time.Millisecond)
	if _, got, _ := strings.Cut(coretest.Tool(t, Reminders{m}, core.Call{}).Text, "I reminded you:"); !strings.Contains(got, "refused") {
		t.Error("it never came")
	}
}

// If memory fails after a reminder came, it must not come over and over.
func TestDeliverOnce(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	m := &full{FakeMemory: &coretest.FakeMemory{}}
	m.FakeMemory.Save(t.Context(), core.Item{Kind: Reminder, Text: "once", At: time.Now()})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	said := 0
	Deliver(ctx, m, 2*time.Millisecond, func(context.Context, string) error { said++; return nil })
	left, _ := m.List(t.Context(), Reminder)
	if got, _ := m.List(t.Context(), Reminded); said != 1 || m.failed != 3 || len(left) != 0 || len(got) != 1 {
		t.Errorf("said %d times, memory failed %d times, left %v, traces %v", said, m.failed, left, got)
	}
}

// full is a memory that can't save the first three times.
type full struct {
	*coretest.FakeMemory
	failed int
}

func (f *full) Save(ctx context.Context, i core.Item) (int64, error) {
	if f.failed < 3 {
		f.failed++
		return 0, errors.New("the disk is full")
	}
	return f.FakeMemory.Save(ctx, i)
}
