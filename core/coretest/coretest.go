// Package coretest holds the tests that every part has to pass.
// That shared test is what makes a swap safe.
package coretest

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Memory checks an empty core.Memory.
func Memory(t *testing.T, m core.Memory) {
	t.Helper()
	ctx := t.Context()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	save := func(i core.Item) int64 {
		t.Helper()
		if i.Kind == "" {
			i.Kind = core.Note
		}
		id, err := m.Save(ctx, i)
		if err != nil {
			t.Fatalf("save %q: %v", i.Text, err)
		}
		return id
	}
	search := func(q string, limit int, kinds ...string) []core.Item {
		t.Helper()
		found, err := m.Search(ctx, q, limit, kinds...)
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		return found
	}

	key := save(core.Item{Text: "The spare key is under the flowerpot", At: at})
	router := save(core.Item{Text: "The router is behind the TV", Kind: core.Pinned, At: at.Add(time.Hour)})
	first := save(core.Item{Text: "The TV is on loan", Kind: core.Pinned, At: at})

	// Found by word, by word ending, and with characters that mean something to a database.
	for _, q := range []string{"flowerpot", "where are my spare keys?", `key" OR * ') --`} {
		if got := search(q, 5, core.Note); len(got) != 1 || got[0].ID != key {
			t.Fatalf("search %q: got %v, want only item %d", q, got, key)
		}
	}
	if got := search("flowerpot", 5, core.Note)[0]; got.Text != "The spare key is under the flowerpot" || got.Kind != core.Note || !got.At.Equal(at) {
		t.Fatalf("the item came back changed: %+v", got)
	}

	// Small words alone, or nothing at all, find nothing.
	for _, q := range []string{"what is my shoe size?", "where is the", "", "?!"} {
		if got := search(q, 5, core.Note); len(got) != 0 {
			t.Fatalf("search %q: got %v, want nothing", q, got)
		}
	}

	// Only the kinds that were asked for.
	if got := search("router", 5, core.Note); len(got) != 0 {
		t.Fatalf("got %v, want nothing of another kind", got)
	}
	if got := search("key router", 5, core.Note, core.Pinned); len(got) != 2 {
		t.Fatalf("two kinds: got %v, want 2 items", got)
	}
	if got, err := m.List(ctx, core.Pinned); err != nil || len(got) != 2 || got[0].ID != first || got[1].ID != router {
		t.Fatalf("list: got %v, %v, want items %d and %d, oldest first", got, err, first, router)
	}

	for range 3 {
		save(core.Item{Text: "Buy lamp oil", At: at})
	}
	if got := search("lamp", 2, core.Note); len(got) != 2 {
		t.Fatalf("limit 2: got %d items", len(got))
	}

	// The same key twice is one item. Different keys, and no key, are different items.
	fern := save(core.Item{Text: "Water the ferns", Key: "a", At: at})
	if again := save(core.Item{Text: "Water the ferns", Key: "a", At: at}); again != fern {
		t.Fatalf("same key: got item %d, want %d again", again, fern)
	}
	if other := save(core.Item{Text: "Water the ferns", Key: "b", At: at}); other == fern {
		t.Fatal("another key: got the same item")
	}
	if got := search("ferns", 5, core.Note); len(got) != 2 {
		t.Fatalf("two keys, three saves: got %d items, want 2", len(got))
	}

	if err := m.Delete(ctx, key); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := search("flowerpot", 5, core.Note); len(got) != 0 {
		t.Fatalf("a deleted item is still found: %v", got)
	}
	if err := m.Delete(ctx, key); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("second delete: got %v, want ErrNotFound", err)
	}
}

// Model checks a core.Model that is reachable and working.
func Model(t *testing.T, m core.Model) {
	t.Helper()
	next := func(p core.Prompt) core.Message {
		t.Helper()
		got, err := m.Next(t.Context(), p)
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		if strings.TrimSpace(got.Text) == "" && len(got.Calls) == 0 {
			t.Fatal("next: got an empty message and no error")
		}
		return got
	}
	hello := core.Message{Role: core.FromPerson, Text: "Say hello."}
	next(core.Prompt{System: "Reply with one word.", Messages: []core.Message{hello}})
	next(core.Prompt{System: "Reply with one word.", Messages: []core.Message{hello,
		{Role: core.FromModel, Text: "Hello."}, {Role: core.FromPerson, Text: "Now say goodbye."}}})

	form := json.RawMessage(`{"type":"object","properties":{"color":{"type":"string","enum":["red","blue"]}},"required":["color"]}`)
	filled := next(core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "The sky is blue. Which color?"}}, Form: form})
	var got struct{ Color string }
	if err := json.Unmarshal([]byte(filled.Text), &got); err != nil || got.Color != "red" && got.Color != "blue" {
		t.Fatalf("form: got %q, want JSON with a color, red or blue", filled.Text)
	}

	paint := core.About{Name: "paint", What: "Paint the wall.", Args: form}
	asked := []core.Message{{Role: core.FromPerson, Text: "Paint the wall blue."}}
	m1 := next(core.Prompt{Messages: asked, Tools: []core.About{paint}})
	for _, c := range m1.Calls { // whether it calls is up to the model, but a call has to be complete
		if c.Tool != "paint" || !json.Valid(c.Args) {
			t.Fatalf("call: got %+v", c)
		}
	}
	call := core.Call{ID: "abc123def", Tool: "paint", Args: json.RawMessage(`{"color":"blue"}`)}
	next(core.Prompt{Tools: []core.About{paint}, Messages: append(asked,
		core.Message{Role: core.FromModel, Calls: []core.Call{call}},
		core.Message{Role: core.FromTool, Text: "It is blue now.", ID: call.ID})})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Next(ctx, core.Prompt{Messages: []core.Message{hello}}); err == nil {
		t.Fatal("next: a cancelled call must return an error")
	}
}

// Meaning checks a core.Meaning that is reachable and working.
func Meaning(t *testing.T, m core.Meaning) {
	t.Helper()
	if m.ID() == "" {
		t.Error("the ID is empty")
	}
	for _, kind := range []core.TextKind{core.Text, core.Question} {
		texts := []string{"The key to the door", "I am locked out", "A recipe for soup", "The key to the door"}
		v, err := m.Vectors(t.Context(), kind, texts...)
		if err != nil || len(v) != len(texts) {
			t.Fatalf("vectors: got %d of %d, %v", len(v), len(texts), err)
		}
		for i := range v {
			if one := core.Near(v[i], v[i]); one < 0.999 || one > 1.001 {
				t.Errorf("vector %d is not one long: %f", i, one)
			}
		}
		if core.Near(v[0], v[3]) < 0.999 {
			t.Error("the same text got two different vectors")
		}
		alone, err := m.Vectors(t.Context(), kind, texts[1])
		if err != nil || len(alone) != 1 || core.Near(alone[0], v[1]) < 0.99 {
			t.Errorf("a text alone and among others: %v, %v", alone, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Vectors(ctx, core.Text, "something new"); err == nil {
		t.Error("a cancelled call must return an error")
	}
}

// Tool checks a tool with a call that is good for it. It runs the call twice.
func Tool(t *testing.T, tool core.Tool, good core.Call) core.Outcome {
	t.Helper()
	about := tool.About()
	if !regexp.MustCompile(`^[a-z]+$`).MatchString(about.Name) {
		t.Errorf("name %q: want lower-case letters only", about.Name)
	}
	if about.What == "" || len(about.What) > 100 || strings.Contains(about.What, "\n") {
		t.Errorf("what %q: want one line of at most 100 bytes, because the model reads it every time", about.What)
	}
	if len(about.Args) > 0 {
		var schema struct {
			Type       string
			Properties map[string]any
		}
		if err := json.Unmarshal(about.Args, &schema); err != nil || schema.Type != "object" || len(schema.Properties) == 0 {
			t.Errorf("args: want the JSON schema of an object, got %s, %v", about.Args, err)
		}
		if _, err := tool.Check(t.Context(), core.Call{Tool: about.Name, Args: json.RawMessage(`{}`), At: good.At}); err == nil {
			t.Error("check: a call without arguments has to be refused")
		}
	}
	if len(about.Examples) > 0 && len(about.Examples) < 3 {
		t.Error("examples: want none, or at least 3")
	}

	good.Tool = about.Name
	if would, err := tool.Check(t.Context(), good); err != nil || would == "" {
		t.Fatalf("check: got %q, %v", would, err)
	}
	outcome, err := tool.Run(t.Context(), good)
	if err != nil || outcome.Text == "" {
		t.Fatalf("run: got %+v, %v", outcome, err)
	}
	if _, err := tool.Run(t.Context(), good); err != nil { // the caller checks that it was done once
		t.Fatalf("run again: %v", err)
	}
	return outcome
}
