package chat

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct{ text, command, rest string }{
		{"", "", ""},
		{" \n", "", ""},
		{"Buy oil", "/save", "Buy oil"},
		{" Where is it? ", "/ask", "Where is it?"},
		{"Որտե՞ղ է", "/ask", "Որտե՞ղ է"},
		{"Is it? No.", "/save", "Is it? No."},
		{"/FIND  lamp oil", "/find", "lamp oil"},
		{"/pin\nTwo\nlines", "/pin", "Two\nlines"},
		{"/delete_12", "/delete", "12"},
		{"/delete_12 now", "/delete_12", "now"},
	} {
		if command, rest := parse(tc.text); command != tc.command || rest != tc.rest {
			t.Errorf("%q: got %q %q, want %q %q", tc.text, command, rest, tc.command, tc.rest)
		}
	}
}

// A message that is delivered again is saved once, and keeps its number.
func TestSameKey(t *testing.T) {
	c := Chat{Core: core.Core{Memory: &coretest.FakeMemory{}}}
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

type model func(ctx context.Context) (string, error)

func (m model) Complete(ctx context.Context, _, _ string) (string, error) { return m(ctx) }

// Busy runs while the model works, and has returned before the answer is handed over.
func TestBusy(t *testing.T) {
	memory := &coretest.FakeMemory{}
	core.Core{Memory: memory}.Save(t.Context(), "The lamp is on the shelf", false)
	started, returned := make(chan struct{}), false
	c := Chat{
		Core: core.Core{Memory: memory, Model: model(func(context.Context) (string, error) {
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
	got, err := c.Reply(t.Context(), Message{Text: "Where is the lamp?"})
	if err != nil || !strings.HasPrefix(got, "On the shelf.\n\nNotes that match:\n[1]") || !returned {
		t.Errorf("got %q, %v, busy returned: %v", got, err, returned)
	}
	c.Busy = nil
	c.Core.Model = model(func(context.Context) (string, error) { return "", errors.New("stopped") })
	if got, err := c.Reply(t.Context(), Message{Text: "Where is the lamp?"}); err != nil || !strings.HasPrefix(got, "No answer from the model") {
		t.Errorf("got %q, %v", got, err)
	}
}
