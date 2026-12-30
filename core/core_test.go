package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestFakeMemory(t *testing.T) { coretest.Memory(t, &coretest.FakeMemory{}) }

type fakeModel struct {
	calls  int
	user   string // the last message
	said   []string
	system string
	err    error
}

func (f *fakeModel) Complete(_ context.Context, system string, said ...string) (string, error) {
	f.calls++
	f.system = system
	f.user, f.said = said[len(said)-1], said
	if f.err != nil {
		return "", f.err
	}
	return "Under the flowerpot.", nil
}

func TestSaveRejects(t *testing.T) {
	c := core.Core{Memory: &coretest.FakeMemory{}}
	if _, err := c.Save(t.Context(), "  \n", false); !errors.Is(err, core.ErrEmpty) {
		t.Errorf("empty: got %v", err)
	}
	if _, err := c.Save(t.Context(), strings.Repeat("ա", core.MaxText+1), false); !errors.Is(err, core.ErrTooLong) {
		t.Errorf("too long: got %v", err)
	}
	if _, err := c.Save(t.Context(), strings.Repeat("ա", core.MaxText), false); err != nil {
		t.Errorf("exactly the limit: got %v", err)
	}
}

func TestAsk(t *testing.T) {
	model := &fakeModel{}
	c := core.Core{Memory: &coretest.FakeMemory{}, Model: model}
	c.Save(t.Context(), "The spare key is under the flowerpot", false)
	c.Save(t.Context(), "Our flat is number 12", true)
	c.Save(t.Context(), "Buy lamp oil", false)

	// No matching note: no model call.
	got, err := c.Ask(t.Context(), "What is my shoe size?")
	if err != nil || got.Text != core.NothingSaved || model.calls != 0 {
		t.Fatalf("no match: got %+v, %v, %d model calls", got, err, model.calls)
	}

	// A match: the model sees that note and the pinned one, and nothing else.
	got, err = c.Ask(t.Context(), "Where is my spare key?")
	if err != nil || got.Text != "Under the flowerpot." || len(got.Notes) != 2 {
		t.Fatalf("match: got %+v, %v", got, err)
	}
	if !strings.Contains(model.user, "flowerpot") || !strings.Contains(model.user, "number 12") || strings.Contains(model.user, "lamp") {
		t.Fatalf("the model saw the wrong notes:\n%s", model.user)
	}

	// The model is down, or there is none: you still get the notes.
	model.err = errors.New("down")
	for _, c.Model = range []core.Model{model, nil} {
		got, err = c.Ask(t.Context(), "Where is my spare key?")
		if err != nil || got.ModelErr == nil || len(got.Notes) != 2 {
			t.Fatalf("model down: got %+v, %v", got, err)
		}
	}
}

// However long the notes are, the model gets little text, and the pinned note is always in it.
func TestAskKeepsThePromptShort(t *testing.T) {
	for _, long := range []string{strings.Repeat("tomatoes ", core.MaxText/9), "tomatoes " + strings.Repeat("ա", core.MaxText-9)} {
		model := &fakeModel{}
		c := core.Core{Memory: &coretest.FakeMemory{}, Model: model}
		c.Save(t.Context(), "Our flat is number 12", true)
		c.Save(t.Context(), "Buy tomatoes", false)
		for range 4 {
			c.Save(t.Context(), long, false)
		}
		got, err := c.Ask(t.Context(), "Where do the tomatoes go? "+strings.Repeat("ա", 2000))
		if err != nil || len(got.Notes) != 6 {
			t.Fatalf("got %d notes, %v", len(got.Notes), err)
		}
		if len(model.user) > 3300 || !utf8.ValidString(model.user) || !strings.Contains(model.user, "tomatoes") {
			t.Errorf("a prompt of %d bytes:\n%.200s", len(model.user), model.user)
		}
	}
}

func TestChat(t *testing.T) {
	model := &fakeModel{}
	c := core.Core{Memory: &coretest.FakeMemory{}, Model: model}
	c.Save(t.Context(), "The spare key is under the flowerpot", false)

	// No matching note: the message goes to the model as it is, after what was said before.
	before := make([]string, 2, 10)
	before[0], before[1] = "Hi", "Hello!"
	got, err := c.Chat(t.Context(), before, "How are you?")
	if err != nil || got.Text == "" || len(got.Notes) != 0 || strings.Join(model.said, "|") != "Hi|Hello!|How are you?" {
		t.Fatalf("got %+v, %v, the model saw %q", got, err, model.said)
	}
	if before[:3][2] != "" {
		t.Error("what was said before was changed")
	}

	// The date comes only with a message about time, and About goes into the instructions.
	c.About = "Your name is Ada."
	c.Chat(t.Context(), nil, "What day is it?")
	if !strings.Contains(model.user, time.Now().Format("2006")) || !strings.HasSuffix(model.system, "Your name is Ada.") {
		t.Errorf("the model saw %q and %q", model.system, model.user)
	}

	got, err = c.Chat(t.Context(), nil, "Where is my key?")
	if err != nil || len(got.Notes) != 1 || !strings.Contains(model.user, "flowerpot") || !strings.Contains(model.user, "Where is my key?") {
		t.Fatalf("got %+v, %v, the model saw %q", got, err, model.said)
	}

	for range 4 {
		c.Save(t.Context(), "tomatoes "+strings.Repeat("ա", core.MaxText-9), true)
	}
	c.Chat(t.Context(), nil, "tomatoes "+strings.Repeat("ա", 5000))
	if len(model.user) > 2100 || !utf8.ValidString(model.user) {
		t.Errorf("a message of %d bytes", len(model.user))
	}
}

type titler func(note string) (string, error)

func (f titler) Complete(_ context.Context, _ string, said ...string) (string, error) {
	return f(said[len(said)-1])
}

func TestWriteTitles(t *testing.T) {
	memory := &coretest.FakeMemory{}
	c := core.Core{Memory: memory}
	c.Save(t.Context(), "The spare key is under the flowerpot", false)
	c.Save(t.Context(), "Buy lamp oil", false)
	if err := c.WriteTitles(t.Context()); !errors.Is(err, core.ErrNoModel) {
		t.Errorf("no model: got %v", err)
	}

	// The model stops after the first note. The next call goes on with the second.
	calls := 0
	c.Model = titler(func(note string) (string, error) {
		if calls++; calls == 2 {
			return "", errors.New("down")
		}
		if strings.Contains(note, "flowerpot") {
			return "Title: Locked out, door, door, DOOR", nil
		}
		return "?!", nil // no usable word: the note is not tried again
	})
	if err := c.WriteTitles(t.Context()); err == nil {
		t.Error("the model was down, and there was no error")
	}
	for range 2 {
		if err := c.WriteTitles(t.Context()); err != nil {
			t.Error(err)
		}
	}
	if calls != 3 {
		t.Errorf("%d model calls, want 3", calls)
	}
	if got, err := c.Find(t.Context(), "I'm locked out"); err != nil || len(got) != 1 || !strings.Contains(got[0].Text, "flowerpot") {
		t.Errorf("got %v, %v", got, err)
	}
}
