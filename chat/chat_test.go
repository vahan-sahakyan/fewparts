package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct{ text, command, rest, without string }{ // without a model, if that differs
		{"", "", "", ""},
		{" \n", "", "", ""},
		{"Buy oil", "/chat", "Buy oil", "/save"},
		{" Where is it? ", "/chat", "Where is it?", "/ask"},
		{"Որտե՞ղ է", "/chat", "Որտե՞ղ է", "/ask"},
		{"Is it? No.", "/chat", "Is it? No.", "/save"},
		{"Remember that the lamp is upstairs", "/save", "The lamp is upstairs", ""},
		{"please remember: buy oil", "/save", "Buy oil", ""},
		{"remember to buy\noil", "/save", "Buy\noil", ""},
		{"Հիշիր, որ լամպը վերևում է", "/save", "Լամպը վերևում է", ""},
		{"Запомни, что ключ у соседа", "/save", "Ключ у соседа", ""},
		{"Remember", "/chat", "Remember", "/save"},
		{"Remind me to call mom", "/remind", "Remind me to call mom", "/save"},
		{"can you please set an alarm for 7?", "/remind", "can you please set an alarm for 7?", "/ask"},
		{"What did you remind me of", "/chat", "What did you remind me of", "/save"},
		{"remembering is hard", "/chat", "remembering is hard", "/save"},
		{"Remember my trip?", "/chat", "Remember my trip?", "/ask"},
		{"/FIND  lamp oil", "/find", "lamp oil", ""},
		{"/pin\nTwo\nlines", "/pin", "Two\nlines", ""},
		{"/delete_12", "/delete", "12", ""},
		{"/delete_12 now", "/delete_12", "now", ""},
	} {
		if command, rest := parse(tc.text, true); command != tc.command || rest != tc.rest {
			t.Errorf("%q: got %q %q, want %q %q", tc.text, command, rest, tc.command, tc.rest)
		}
		if tc.without == "" {
			tc.without = tc.command
		}
		if command, _ := parse(tc.text, false); command != tc.without {
			t.Errorf("%q without a model: got %q, want %q", tc.text, command, tc.without)
		}
	}
}

// A message that is delivered again is saved once, and keeps its number.
func TestSameKey(t *testing.T) {
	c := &Chat{Core: core.Core{Memory: &coretest.FakeMemory{}}}
	for range 2 {
		got, err := c.Reply(t.Context(), Message{Text: "The lamp is on the shelf", At: time.Now(), Key: "a:1"})
		if err != nil || got != "Saved as 1. Undo: /delete_1" {
			t.Errorf("got %q, %v", got, err)
		}
	}
	if got, _ := c.Reply(t.Context(), Message{Text: "/find lamp"}); strings.Count(got, "lamp") != 1 {
		t.Errorf("got %q, want one note", got)
	}
}

type model func(said []string) (string, error)

func (m model) Complete(_ context.Context, _ string, said ...string) (string, error) { return m(said) }

// Busy runs while the model works, and has returned before the answer is handed over.
func TestBusy(t *testing.T) {
	memory := &coretest.FakeMemory{}
	core.Core{Memory: memory}.Save(t.Context(), "The lamp is on the shelf", false)
	started, returned := make(chan struct{}), false
	c := &Chat{
		Core: core.Core{Memory: memory, Model: model(func([]string) (string, error) {
			<-started
			return "On the shelf.", nil
		})},
		Busy: func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			time.Sleep(10 * time.Millisecond)
			returned = true
		},
	}
	got, err := c.Reply(t.Context(), Message{Text: "/ask Where is the lamp?"})
	if err != nil || !strings.HasPrefix(got, "On the shelf.\n\nNotes that match:\n[1]") || !returned {
		t.Errorf("got %q, %v, busy returned: %v", got, err, returned)
	}
	c.Busy = nil
	c.Core.Model = model(func([]string) (string, error) { return "", errors.New("stopped") })
	if got, err := c.Reply(t.Context(), Message{Text: "/ask Where is the lamp?"}); err != nil || !strings.HasPrefix(got, "No answer from the model") {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestConversation(t *testing.T) {
	var saw []string
	c := &Chat{Core: core.Core{Memory: &coretest.FakeMemory{}, Model: model(func(said []string) (string, error) {
		saw = said
		if len(said) > 1 && len(said)%2 == 0 {
			t.Errorf("out of turn: %q", said)
		}
		return fmt.Sprintf("reply to %.10s", said[len(said)-1]), nil
	})}}
	say := func(text string) string {
		t.Helper()
		got, err := c.Reply(t.Context(), Message{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	say("Hi")
	if got := say("I'm Ani"); got != "reply to I'm Ani" || strings.Join(saw, "|") != "Hi|reply to Hi|I'm Ani" {
		t.Errorf("got %q, the model saw %q", got, saw)
	}
	say("Remember that the lamp is on the shelf") // no model call, and not part of the conversation
	if got := say("Where is the lamp?"); !strings.HasSuffix(got, "Notes that match:\n[1] 0001-01-01  The lamp is on the shelf") || len(saw) != 5 {
		t.Errorf("got %q, the model saw %q", got, saw)
	}
	if got := say("The lamp is nice"); strings.Contains(got, "Notes") {
		t.Errorf("notes below something that was no question: %q", got)
	}
	say("/new")
	if say("Hi"); len(saw) != 1 {
		t.Errorf("after /new the model saw %q", saw)
	}

	// A long conversation stays short for the model, and its start moves only now and then.
	moved, first := 0, ""
	for i := range 40 {
		say(fmt.Sprintf("message %d %s", i, strings.Repeat("x", 100)))
		if size := len(strings.Join(saw, "")); size > maxSaid+300 {
			t.Fatalf("the model got %d bytes", size)
		}
		if saw[0] != first {
			moved, first = moved+1, saw[0]
		}
	}
	if moved > 8 {
		t.Errorf("the start moved %d times in 40 messages", moved)
	}
	say(strings.Repeat("x", 5000))
	say("Hi")

	// If the model fails, the next message starts afresh.
	works := c.Core.Model
	c.Core.Model = model(func([]string) (string, error) { return "", errors.New("too long") })
	if got := say("Hi"); !strings.Contains(got, "gave no answer") {
		t.Errorf("got %q", got)
	}
	c.Core.Model = works
	if say("Hi"); len(saw) != 1 {
		t.Errorf("after a failure the model saw %q", saw)
	}
}
