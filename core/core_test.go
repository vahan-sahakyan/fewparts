package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestFakeMemory(t *testing.T) { coretest.Memory(t, &coretest.FakeMemory{}) }

type fakeModel struct {
	calls int
	user  string
	err   error
}

func (f *fakeModel) Complete(_ context.Context, _, user string) (string, error) {
	f.calls++
	f.user = user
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
