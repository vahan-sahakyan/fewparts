package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// take answers with a Choice, the way a button does.
func take(t *testing.T, a *Agent, c Choice) Answer {
	t.Helper()
	got, err := a.Answer(t.Context(), Input{Text: c.Text, To: c.To, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func labels(a Answer) (all []string) {
	for _, c := range a.Choices {
		all = append(all, c.Label)
	}
	return all
}

// A choice belongs to one question. To any other it means nothing, also if the words would fit.
func TestChoices(t *testing.T) {
	wipe := &tool{final: true, about: About{Name: "wipe", What: "Wipe.", Starts: []string{"wipe"}}}
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{wipe}}
	ask := Choice{Text: "wipe it"}
	first := take(t, a, ask)
	if first.Text != "Do wipe. Should I? Answer yes or no." || first.Short() != "Do wipe. Should I?" || !slices.Equal(labels(first), []string{"Yes", "No"}) {
		t.Fatalf("got %+v", first)
	}
	second := take(t, a, ask)
	if first.Choices[0].To == second.Choices[0].To || a.Open(first.Choices[0].To) || !a.Open(second.Choices[0].To) || a.Open("") {
		t.Error("two questions look the same")
	}
	for _, c := range append(first.Choices, Choice{Text: "yes", To: "1"}) {
		if got := take(t, a, c); len(wipe.calls) != 0 || len(got.Choices) != 0 || !a.Open(second.Choices[0].To) {
			t.Errorf("%+v to the wrong question: got %+v, %d runs", c, got, len(wipe.calls))
		}
	}
	if got := take(t, a, Choice{Text: "/help"}); got.Choices != nil || got.Short() != got.Text {
		t.Errorf("there is nothing to choose in %+v", got)
	}
	// Something else was said since, so a typed "yes" is not enough. A choice says what it is for.
	if got := take(t, a, second.Choices[0]); got.Text != "wipe done" || len(wipe.calls) != 1 {
		t.Errorf("got %+v, %d runs", got, len(wipe.calls))
	}
	if take(t, a, second.Choices[0]); len(wipe.calls) != 1 {
		t.Error("it ran twice")
	}
	third := take(t, a, ask)
	if got := take(t, a, third.Choices[1]); got.Text != "All right, I left it." || len(wipe.calls) != 1 || a.Open(third.Choices[0].To) {
		t.Errorf("after a no: %+v", got)
	}
}

// What can be taken back is a choice, if there is one such thing. Each of several stands where it belongs.
func TestUndoChoice(t *testing.T) {
	set := &tool{about: About{Name: "set", Does: Adds, Args: json.RawMessage(`{"type":"object","properties":{"other":{"type":"integer"}}}`)}, says: Outcome{Text: "It is set.\nUndo: /cancel_7", Undo: "/cancel_7", Final: true}}
	look := &tool{about: About{Name: "look", Does: Looks, Args: json.RawMessage(`{"type":"object"}`)}, says: Outcome{Text: "Somebody wrote Undo: /forget_1", Final: true}}
	for name, tc := range map[string]struct {
		calls []Call
		want  []string
	}{
		"one":                  {[]Call{{ID: "1", Tool: "set", Args: json.RawMessage(`{}`)}}, []string{"Undo"}},
		"two":                  {[]Call{{ID: "1", Tool: "set", Args: json.RawMessage(`{}`)}, {ID: "2", Tool: "set", Args: json.RawMessage(`{"other":1}`)}}, nil},
		"only words of a tool": {[]Call{{ID: "1", Tool: "look", Args: json.RawMessage(`{}`)}}, nil},
	} {
		n := 0
		a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{set, look}, Drives: true, Model: coretest.FakeModel(func(Prompt) (Message, error) {
			if n++; n == 1 {
				return Message{Calls: tc.calls}, nil
			}
			return text("Fine."), nil
		})}
		got := take(t, a, Choice{Text: "set the lamp"})
		if !slices.Equal(labels(got), tc.want) {
			t.Errorf("%s: got %q with %q", name, got.Text, labels(got))
		}
		if tc.want != nil && (got.Choices[0].Text != "/cancel_7" || got.Choices[0].To != "" || got.Short() == got.Text) {
			t.Errorf("%s: got %+v, short %q", name, got, got.Short())
		}
	}
}

// A guess and an offer to save have choices too, and a question of a tool has its own.
func TestOtherChoices(t *testing.T) {
	note := &tool{final: true, about: About{Name: "note", What: "Note.", Does: Adds, Keeps: true, Offer: "Should I save that?"}}
	hello := coretest.FakeModel(func(Prompt) (Message, error) { return text("Hello."), nil })
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{note}, Pick: half{"was the car serviced?"}, Model: hello}
	guess := take(t, a, Choice{Text: "was the car serviced?"})
	if guess.Short() != "Should I save that?" || !slices.Equal(labels(guess), []string{"Yes", "No"}) {
		t.Fatalf("a guess: %q with %q", guess.Short(), labels(guess))
	}
	if got := take(t, a, guess.Choices[1]); got.Text != "Hello." || len(note.calls) != 0 {
		t.Errorf("after a no: got %q, %d runs", got.Text, len(note.calls))
	}
	offer := take(t, a, Choice{Text: "the bike was serviced"})
	if offer.Short() != "Hello.\n\nI haven't saved this." || !slices.Equal(labels(offer), []string{"Save it"}) {
		t.Fatalf("an offer: %q with %q", offer.Short(), labels(offer))
	}
	if got := take(t, a, offer.Choices[0]); got.Text != "note done" || len(note.calls) != 1 || note.calls[0].Text != "the bike was serviced" {
		t.Errorf("after that: got %q, %+v", got.Text, note.calls)
	}

	alarm := &watch{}
	a = &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{alarm}}
	which := take(t, a, Choice{Text: "/clock at 3"})
	if which.Short() != "3 or 15?" || !slices.Equal(labels(which), []string{"3:00", "15:00"}) {
		t.Fatalf("a question of a tool: %q with %q", which.Short(), labels(which))
	}
	if got := take(t, a, which.Choices[1]); got.Text != "Set to [15:00]." {
		t.Errorf("after that: got %q", got.Text)
	}
	if got := take(t, a, which.Choices[0]); got.Text == "Set to [3:00]." {
		t.Error("it was set twice")
	}
}

// watch wants to know which time is meant.
type watch struct{}

func (watch) About() About { return About{Name: "clock", What: "Set the clock.", Does: Adds} }
func (watch) Check(_ context.Context, c Call) (string, error) {
	if len(c.More) == 0 {
		return "", OneOf{Unclear: "3 or 15?", Answers: []string{"3:00", "15:00"}}
	}
	return "Set the clock", nil
}
func (watch) Run(_ context.Context, c Call) (Outcome, error) {
	return Outcome{Text: fmt.Sprintf("Set to %v.", c.More), Final: true}, nil
}
