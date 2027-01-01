package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestFakeLog(t *testing.T) {
	l := &coretest.FakeLog{}
	coretest.Log(t, l, l.Entries)
}

type named struct {
	Model
	traits Traits
}

func (n named) Now(context.Context) (Model, Traits) { return n.Model, n.traits }
func (named) Lines(context.Context) []string        { return nil }

// What is logged has to be enough to see where a bad answer came from.
func TestLogsAll(t *testing.T) {
	l, memory := &coretest.FakeLog{}, &coretest.FakeMemory{}
	memory.Save(t.Context(), Item{Kind: Note, Text: "The lamp is blue"})
	look := &tool{final: true, about: About{Name: "look", What: "Look.", Does: Looks}}
	wake := &tool{final: true, about: About{Name: "wake", What: "Wake.", Does: Adds, Args: when, Verbs: []string{"set"}}, says: Outcome{Text: "It is set.", Final: true, Saved: 9}}
	var saw Prompt
	a := &Agent{Memory: memory, Log: l, Version: "abc", Tools: []Tool{look, wake},
		Model: named{driver(t, &saw, text("I've set it."), calls("wake", "{}", "fly", "seven"), calls("wake", `{"when":"7"}`), text("Good night."), text("It was blue.")), Traits{Name: "big", Drives: true}}}

	say(t, a, "wake me at 7")
	a.Told("", "Reminder: wake up")
	say(t, a, "is the lamp still blue?")
	say(t, a, "/look")
	all := l.Entries()
	if len(all) != 4 {
		t.Fatalf("got %d entries: %+v", len(all), all)
	}
	first := all[0]
	if first.Said != "wake me at 7" || first.Answer != "From /wake:\nIt is set.\n\nGood night." || first.Version != "abc" || !slices.Equal(first.Items, []int64{9}) || !strings.HasPrefix(first.Read, "wake me at 7\n\n(From the program, not from the person: it is ") {
		t.Errorf("got %+v", first)
	}
	var steps []string
	for _, s := range first.Steps {
		s.Seconds = 0
		b, _ := json.Marshal(s)
		steps = append(steps, string(b))
	}
	want := []string{
		`{"model":"big","wrote":"I've set it."}`, // which nobody gets to see otherwise
		`{"remark":"(A remark from the program. The person sees neither this nor your answer above. You wrote \"I've set it.\", but no tool did that. Call the tool now, or answer the message of the person again, without that.)"}`,
		`{"model":"big","calls":[{"tool":"wake","args":{}},{"tool":"fly","args":"seven"}]}`,
		`{"tool":"wake","by":"model","how":"refused","said":"\"when\" is missing"}`,
		`{"tool":"fly","by":"model","how":"refused","said":"there is no such tool"}`,
		`{"model":"big","calls":[{"tool":"wake","args":{"when":"7"}}]}`,
		`{"tool":"wake","by":"model","how":"ran","said":"It is set."}`,
		`{"model":"big","wrote":"Good night."}`,
	}
	if !slices.Equal(steps, want) {
		t.Errorf("got the steps\n%s\nwant\n%s", strings.Join(steps, "\n"), strings.Join(want, "\n"))
	}
	if told := all[1]; told.Answer != "Reminder: wake up" || told.Said != "" || told.Talk != "" || told.At.IsZero() {
		t.Errorf("got %+v", told)
	}
	if next := all[2]; next.Talk != first.Talk || next.Number != 2 || next.Sees != 1 || next.Steps[0].Told != "Reminder: wake up" || !strings.Contains(next.Read, "The lamp is blue") || !slices.Equal(next.Items, []int64{1}) {
		t.Errorf("got %+v", next)
	}
	if hand := all[3]; hand.Sees != 0 || len(hand.Steps) != 1 || hand.Steps[0].By != "person" {
		t.Errorf("got %+v", hand)
	}
}

// What the program did in place of a call has to be there, too.
func TestLogsSkipped(t *testing.T) {
	l, memory := &coretest.FakeLog{}, &coretest.FakeMemory{}
	keep := &tool{about: About{Name: "keep", What: "Keep.", Does: Adds, Keeps: true, Verbs: []string{"saved"}}}
	b := buzz{&tool{about: About{Name: "buzz", What: "Buzz.", Does: Adds, Args: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)}}}
	var saw Prompt
	a := &Agent{Memory: memory, Log: l, Keep: true, Tools: []Tool{keep, b}, Drives: true,
		Model: driver(t, &saw, calls("keep", "{}", "buzz", "{}"), calls("buzz", "{}"), text("Good."))}
	say(t, a, "my bike is in the cellar")
	var hows []string
	for _, s := range l.Entries()[0].Steps {
		if s.Tool != "" {
			hows = append(hows, s.Tool+" "+s.How)
		}
	}
	if want := []string{"keep skipped", "buzz skipped", "buzz skipped"}; !slices.Equal(hows, want) || !slices.Contains(l.Entries()[0].Items, 1) {
		t.Errorf("got %q in %+v", hows, l.Entries()[0])
	}
}

func TestLogsTalks(t *testing.T) {
	l := &coretest.FakeLog{}
	fail := false
	a := &Agent{Memory: &coretest.FakeMemory{}, Log: l, Room: 1200, Model: coretest.FakeModel(func(Prompt) (Message, error) {
		if fail {
			return Message{}, errors.New("no connection")
		}
		return text("Yes."), nil
	})}
	say(t, a, "one")
	say(t, a, "/new")
	say(t, a, "two")
	fail = true
	say(t, a, "three")
	fail = false
	for range 12 {
		say(t, a, "a long one "+strings.Repeat("x", 100))
	}
	all := l.Entries()
	if all[0].Talk != all[1].Talk || all[1].Talk == all[2].Talk || all[2].Talk != all[3].Talk || all[3].Talk != all[4].Talk {
		t.Errorf("the conversations are mixed up: %+v", all[:5])
	}
	if s := all[3].Steps; len(s) != 1 || s[0].Failed != "no connection" {
		t.Errorf("got %+v", s)
	}
	if last := all[len(all)-1]; last.Number != 14 || last.Sees < 4 || last.Sees > 14 { // the first ones didn't fit any more
		t.Errorf("message %d still sees %d", last.Number, last.Sees)
	}

	// What comes again is there once, and a log that fails loses no answer.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fail = true
	if _, err := a.Reply(ctx, Input{Text: "again", At: time.Now()}); err == nil || len(l.Entries()) != len(all) {
		t.Errorf("got %v, and %d entries more", err, len(l.Entries())-len(all))
	}
	fail = false
	a.Log = broken{}
	if got := say(t, a, "again"); got != "Yes." && !strings.HasPrefix(got, "Yes.\n") {
		t.Errorf("got %q", got)
	}
}

type broken struct{}

func (broken) Write(Entry) error        { return errors.New("the disk is full") }
func (broken) Forget(Item) (int, error) { return 0, errors.New("the disk is full") }

// After /forget, the running conversation doesn't know it either, whatever words the model found for it.
func TestForgetsInTalk(t *testing.T) {
	memory := &coretest.FakeMemory{}
	id, _ := memory.Save(t.Context(), Item{Kind: Note, Text: "The lamp is in the attic"})
	forget := removes{&tool{final: true, about: About{Name: "forget", What: "Forget."}}, memory}
	var saw Prompt
	a := &Agent{Memory: memory, Tools: []Tool{forget}, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		saw = p
		return text("It is under the roof."), nil
	})}
	say(t, a, "good morning to you")
	say(t, a, "where is the lamp?")
	say(t, a, "and who put it there?")
	if id != 1 || !strings.Contains(chat(saw), "attic") {
		t.Fatalf("the test is wrong: %s", chat(saw))
	}
	say(t, a, "/forget 1")
	say(t, a, "so what now?")
	if got := chat(saw); strings.Count(got, "roof") != 1 || strings.Contains(got, "attic") || !strings.Contains(got, "good morning") { // the one before is the answer to good morning
		t.Errorf("got %s", got)
	}
}
