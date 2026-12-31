package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestFakeMeaning(t *testing.T) { coretest.Meaning(t, &coretest.FakeMeaning{}) }

func TestPick(t *testing.T) {
	status := &tool{final: true, about: About{Name: "status", What: "Look.", Does: Looks, Examples: []string{"server up", "disk full", "machine hot"}}}
	hidden := &tool{final: true, about: About{Name: "hidden", What: "Server, server, server.", Does: Looks}}
	fake := &coretest.FakeMeaning{}
	said := 0
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{status, hidden}, Pick: &ByMeaning{Meaning: fake, Least: 0.5},
		Model: coretest.FakeModel(func(Prompt) (Message, error) { said++; return text("Hello."), nil })}
	for text, want := range map[string]string{
		"machine full?":     "status done",
		"hi, a joke":        "Hello.",
		"something else":    "Hello.",
		"I like my machine": "Hello.", // one word of three is not near enough
	} {
		if got := say(t, a, text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	if len(hidden.calls) != 0 || len(status.calls) != 1 || said != 3 {
		t.Errorf("%d, %d calls and %d answers", len(hidden.calls), len(status.calls), said)
	}
	fake.Err = errors.New("stopped")
	if got := say(t, a, "machine full?"); got != "Hello." {
		t.Errorf("without the model for meanings: got %q", got)
	}
}

type picky struct{ *tool }

func (picky) Fits(text string) bool { return !IsQuestion(text) }

func TestPickIsCareful(t *testing.T) {
	note := picky{&tool{about: About{Name: "note", What: "Keep.", Does: Looks, Examples: []string{"write this down", "keep my words", "store all this"},
		Others: []string{"you forget things"}}}}
	status := &tool{about: About{Name: "status", What: "Look.", Does: Looks, Examples: []string{"server up", "disk full", "machine hot"}}}
	fake := &coretest.FakeMeaning{}
	pick := &ByMeaning{Meaning: fake, Least: 0.5}
	all := []Tool{note, status}
	name := func(text string) string {
		got, sure, err := pick.Pick(t.Context(), text, all)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil {
			return ""
		}
		if !sure {
			return got.About().Name + "?"
		}
		return got.About().Name
	}
	for text, want := range map[string]string{
		"write this down":            "note",
		"write this down?":           "", // a question is not for this tool
		"disk full?":                 "status",
		"you forget all things":      "",
		"are you able to do things?": "",
	} {
		if got := name(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	if pick.Margin = 0.4; name("write this down") != "note" {
		t.Error("nothing else is near, so it has to be picked")
	}
	if pick.Margin = 1; name("write this down") != "note?" {
		t.Error("not sure enough, so it has to be a question")
	}
	if pick.Unsure = -1; name("write this down") != "" {
		t.Error("no questions wanted")
	}
	if !Polite("Could you write this down?") || Polite("are you able to write?") || Polite("please") {
		t.Error("polite")
	}
}

// slow fails after a while, like a server that runs out of time.
type slow struct {
	coretest.FakeMeaning
	left int
}

func (s *slow) Vectors(ctx context.Context, kind TextKind, texts ...string) ([][]float32, error) {
	if s.left -= len(texts); s.left < 0 {
		return nil, errors.New("too slow")
	}
	return s.FakeMeaning.Vectors(ctx, kind, texts...)
}

func TestWarmGoesOnWhereItStopped(t *testing.T) {
	s := &slow{left: 10}
	pick := &ByMeaning{Meaning: s}
	tries := 1
	for ; pick.Warm(t.Context(), nil) != nil; tries++ {
		if s.left = 10; tries > 10 {
			t.Fatal("it starts over every time")
		}
	}
	if tries != 3 {
		t.Errorf("%d tries, want 3", tries)
	}
}

// What the person tells is kept, unless it is a question, or nearly the same as "thank you".
func TestWeigh(t *testing.T) {
	fake := &coretest.FakeMeaning{}
	status := &tool{about: About{Name: "status", What: "Look.", Does: Looks, Examples: []string{"server too warm", "disk full"}, Others: []string{"we met at noon yesterday"}}}
	pick := &ByMeaning{Meaning: fake, Least: 1.1} // never
	for text, want := range map[string]bool{
		"great, thanks": true, "Thank you very much!": true, "good morning Ani": true,
		"I love Ani": false, "great, thanks for the drill, it is in the garage": false, "recommend a long novel": false,
	} {
		if got, err := pick.Weigh(t.Context(), text, nil); err != nil || got.Small != want {
			t.Errorf("%q: got %+v, %v", text, got, err)
		}
	}

	memory := &nearMemory{near: map[string]float64{"the bus was too warm": 0.45, "my cat is called Miso": 1.2, "the note": 0.41}}
	saw := ""
	a := &Agent{Memory: memory, Keep: true, Pick: pick, Kept: func(context.Context) error { return nil }, Tools: []Tool{status},
		Model: coretest.FakeModel(func(p Prompt) (Message, error) { saw = p.Messages[len(p.Messages)-1].Text; return text("Fine."), nil })}
	memory.Save(t.Context(), Item{Kind: Note, Text: "the note"})
	for _, s := range []string{"the bus was too warm", "my cat is called Miso", "thank you very much", "recommend a long novel"} {
		say(t, a, s)
	}
	if kept, _ := memory.List(t.Context(), Said); len(kept) != 3 {
		t.Errorf("kept %v", kept)
	}
	memory.on = true
	for _, s := range []string{"is the server too warm?", "we met at noon today"} { // near a tool, and near small talk
		say(t, a, "/new")
		if say(t, a, s); strings.Contains(saw, "bus") || !strings.Contains(saw, "Miso") || !strings.Contains(saw, "the note") {
			t.Errorf("%q came with %q", s, saw)
		}
	}
	fake.Err = errors.New("stopped") // then all of it is kept
	say(t, a, "thank you very much")
	if kept, _ := memory.List(t.Context(), Said); len(kept) != 5 {
		t.Errorf("kept %v", kept)
	}
}

// nearMemory finds everything, and knows how near it is.
type nearMemory struct {
	coretest.FakeMemory
	near map[string]float64
	on   bool
}

func (m *nearMemory) Search(ctx context.Context, _ string, _ int, kinds ...string) (found []Item, err error) {
	for _, kind := range kinds {
		items, _ := m.List(ctx, kind)
		for _, i := range items {
			if i.Near = m.near[i.Text]; i.Near > 0 && m.on {
				found = append(found, i)
			}
		}
	}
	return found, nil
}
