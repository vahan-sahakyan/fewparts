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
	status := &tool{final: true, about: About{Name: "status", What: "Look.", Examples: []string{"server up", "disk full", "machine hot"}}}
	hidden := &tool{final: true, about: About{Name: "hidden", What: "Server, server, server."}}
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
	note := picky{&tool{about: About{Name: "note", What: "Keep.", Examples: []string{"write this down", "keep my words", "store all this"},
		Others: []string{"you forget things"}}}}
	status := &tool{about: About{Name: "status", What: "Look.", Examples: []string{"server up", "disk full", "machine hot"}}}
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
	if tries != 6 {
		t.Errorf("%d tries, want 6", tries)
	}
}

// What the person tells is kept, unless it is clearly a request or small talk. In doubt it is a fact.
func TestKind(t *testing.T) {
	fake := &coretest.FakeMeaning{}
	pick := &ByMeaning{Meaning: fake, Least: 0.5, Doubt: 0.05}
	for text, want := range map[string]Kind{
		"my sister has a new job":     Telling,
		"the key is under the bed":    Telling,
		"suggest a film for tomorrow": Asking,
		"tell me a long joke":         Asking,
		"great, thank you both":       Chatting,
		"zebra crossing painted":      Telling, // near nothing
	} {
		if got, err := pick.Kind(t.Context(), text); err != nil || got != want {
			t.Errorf("%q: got %v, %v, want %v", text, got, err, want)
		}
	}
	if pick.Sort([3]float64{0.5, 0.54, 0.2}) != Telling || pick.Sort([3]float64{0.5, 0.56, 0.6}) != Chatting {
		t.Error("the doubt")
	}

	memory := &coretest.FakeMemory{}
	saw := ""
	a := &Agent{Memory: memory, Keep: true, Pick: pick, Kept: func(context.Context) error { return nil },
		Model: coretest.FakeModel(func(p Prompt) (Message, error) { saw = p.Messages[len(p.Messages)-1].Text; return text("Fine."), nil })}
	for _, s := range []string{"my brother has a new film job", "suggest a film for tomorrow", "great, thank you both"} {
		say(t, a, s)
	}
	if kept, _ := memory.List(t.Context(), Said); len(kept) != 1 || kept[0].Text != "my brother has a new film job" {
		t.Errorf("kept %v", kept)
	}
	// What was said before helps with an answer. Next to another fact it only confuses.
	say(t, a, "/new")
	if say(t, a, "the film has a sad end"); strings.Contains(saw, "brother") {
		t.Errorf("a fact came with %q", saw)
	}
	if say(t, a, "suggest a film for tomorrow"); !strings.Contains(saw, "brother") {
		t.Errorf("a request came without what helps: %q", saw)
	}
	fake.Err = errors.New("stopped") // then all of it is kept
	say(t, a, "suggest a film for my mother")
	if kept, _ := memory.List(t.Context(), Said); len(kept) != 3 {
		t.Errorf("kept %v", kept)
	}
}
