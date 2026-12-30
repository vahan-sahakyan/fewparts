package core_test

import (
	"errors"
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
