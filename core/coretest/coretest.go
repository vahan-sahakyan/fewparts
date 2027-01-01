// Package coretest holds the tests that every part has to pass.
// That shared test is what makes a swap safe.
package coretest

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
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

	key := save(core.Item{Text: "The spare key is under the flowerpot", At: at, Talk: "a/1"})
	router := save(core.Item{Text: "The router is behind the TV", Kind: core.Pinned, At: at.Add(time.Hour)})
	first := save(core.Item{Text: "The TV is on loan", Kind: core.Pinned, At: at})

	// Found by word, by word ending, and with characters that mean something to a database.
	for _, q := range []string{"flowerpot", "where are my spare keys?", `key" OR * ') --`} {
		if got := search(q, 5, core.Note); len(got) != 1 || got[0].ID != key {
			t.Fatalf("search %q: got %v, want only item %d", q, got, key)
		}
	}
	if got := search("flowerpot", 5, core.Note)[0]; got.Text != "The spare key is under the flowerpot" || got.Kind != core.Note || !got.At.Equal(at) || got.Talk != "a/1" {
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
	if got, err := m.List(ctx, core.Pinned); err != nil || len(got) != 2 || got[0].ID != first || got[1].ID != router || got[0].Talk != "" {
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

// Log checks an empty core.Log. read returns what is in it, oldest first.
func Log(t *testing.T, l core.Log, read func() []core.Entry) {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	write := func(e core.Entry) {
		t.Helper()
		if e.At = at; e.Answer == "" {
			e.Answer = "All right."
		}
		if err := l.Write(e); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	forget := func(i core.Item, want int, left ...string) {
		t.Helper()
		gone, err := l.Forget(i)
		if err != nil {
			t.Fatalf("forget %q: %v", i.Text, err)
		}
		var said []string
		for _, e := range read() {
			said = append(said, e.Said)
		}
		if gone != want || !slices.Equal(said, left) {
			t.Fatalf("forget %q: took out %d and left %q, want %d and %q", i.Text, gone, said, want, left)
		}
	}
	forget(core.Item{ID: 1, Text: "nothing is there yet"}, 0)

	full := core.Entry{At: at, Talk: "a", Number: 1, Sees: 1, Said: "<b>What</b> is\nnew? Ողջույն", Read: "read", Answer: "Not \"much\".", Items: []int64{7}, Seconds: 1.5, Version: "abc",
		Steps: []core.Step{{Told: "told"}, {Picked: "find", Sure: true}, {Model: "m", Wrote: "w", Calls: []core.Asked{{Tool: "find", Args: map[string]any{"words": "x"}}}, Failed: "f", Seconds: 1},
			{Tool: "find", By: "model", How: "ran", Said: "s"}, {Remark: "r"}}}
	write(full)
	if got := read(); len(got) != 1 || !got[0].At.Equal(at) || !reflect.DeepEqual(func() core.Entry { e := got[0]; e.At = at; return e }(), full) {
		t.Fatalf("it came back changed: got %+v, want %+v", got, full)
	}
	forget(core.Item{ID: 7, Text: "by its number"}, 1)

	lamp := core.Item{ID: 3, Text: "The lamp is in the attic."}
	write(core.Entry{Talk: "a", Number: 1, Sees: 1, Said: "one"})
	write(core.Entry{Talk: "a", Number: 2, Sees: 1, Said: "two", Read: "What I told you before:\n2026-01-01  the LAMP is\nin the attic"})
	write(core.Entry{Talk: "b", Number: 1, Sees: 1, Said: "three"})
	write(core.Entry{Talk: "a", Number: 3, Sees: 2, Said: "four", Answer: "It is up there, under the roof."}) // the model could still see two
	write(core.Entry{Talk: "a", Number: 4, Said: "five"})                                                     // no model
	write(core.Entry{Talk: "a", Number: 5, Sees: 3, Said: "six"})                                             // two was out of view
	write(core.Entry{Said: "seven", Answer: "Reminder: the lamp is in the attic"})                            // no conversation
	write(core.Entry{Said: "eight"})
	write(core.Entry{Talk: "b", Number: 2, Said: "nine", Steps: []core.Step{{Model: "m", Calls: []core.Asked{{Tool: "find", Args: map[string]any{"words": "lamp is in the attic, the"}}}}}})
	write(core.Entry{Talk: "b", Number: 3, Said: "ten", Steps: []core.Step{{Model: "m", Calls: []core.Asked{{Tool: "keep", Args: map[string]any{"text": "the lamp is in the attic"}}}}}})
	forget(lamp, 4, "one", "three", "five", "six", "eight", "nine")
	forget(lamp, 0, "one", "three", "five", "six", "eight", "nine")

	// A long text is found by a part of it, because it can be cut somewhere.
	long := core.Item{ID: 4, Text: "The plumber comes on Tuesday, wants to park in the yard, and needs somebody at home until noon"}
	write(core.Entry{Talk: "c", Number: 1, Said: "eleven", Answer: "Wants to park in the yard, and needs some"})
	write(core.Entry{Talk: "c", Number: 2, Said: "twelve", Answer: "Park in the yard."})
	forget(long, 1, "one", "three", "five", "six", "eight", "nine", "twelve")
}

// Talks checks an empty core.Talks.
func Talks(t *testing.T, s core.Talks) {
	t.Helper()
	ctx := t.Context()
	is := func(id, want string) {
		t.Helper()
		if got, err := s.Talk(ctx, id); err != nil || string(got) != want || want == "" && got != nil {
			t.Errorf("%q: got %q, %v, want %q", id, got, err, want)
		}
	}
	save := func(id, was, state string, want error) {
		t.Helper()
		bytes := func(text string) []byte {
			if text == "" {
				return nil
			}
			return []byte(text)
		}
		if err := s.SaveTalk(ctx, id, bytes(was), bytes(state)); !errors.Is(err, want) {
			t.Errorf("save %q in the place of %q: got %v, want %v", state, was, err, want)
		}
	}
	is("a", "")
	save("a", "", "", nil)
	save("a", "", "one'; \x00 --", nil)
	save("b/2", "", "other", nil)
	is("a", "one'; \x00 --")
	save("a", "one'; \x00 --", "two", nil)
	is("a", "two")
	is("b/2", "other")
	if ids, err := s.Talks(ctx); err != nil || !slices.Equal(ids, []string{"a", "b/2"}) {
		t.Errorf("got %q, %v, want the newest first", ids, err)
	}
	// Who doesn't know what is there must not change it, or a conversation that has forgotten something remembers it again.
	save("a", "", "three", core.ErrChanged)
	save("a", "one", "three", core.ErrChanged)
	save("a", "one", "", core.ErrChanged)
	is("a", "two")
	save("a", "two", "", nil)
	is("a", "")
	save("a", "two", "three", core.ErrChanged)
	is("a", "")
	if ids, err := s.Talks(ctx); err != nil || !slices.Equal(ids, []string{"b/2"}) {
		t.Errorf("got %q, %v", ids, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.SaveTalk(ctx, "c", nil, []byte("x")); err == nil {
		t.Error("a cancelled call must return an error")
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

	color := json.RawMessage(`{"type":"object","properties":{"color":{"type":"string","enum":["red","blue"]}},"required":["color"]}`)
	paint := core.About{Name: "paint", What: "Paint the wall.", Args: color}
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
	for _, kind := range []core.TextKind{core.Text, core.Question} {
		if m.ID(kind) == "" {
			t.Error("the ID is empty")
		}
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
			Required   []string
		}
		if err := json.Unmarshal(about.Args, &schema); err != nil || schema.Type != "object" || len(schema.Properties) == 0 {
			t.Errorf("args: want the JSON schema of an object, got %s, %v", about.Args, err)
		}
		if len(schema.Required) == 0 && len(schema.Properties) > 0 && schema.Properties["text"] == nil {
			if _, err := tool.Check(t.Context(), core.Call{Tool: about.Name, By: core.ByModel, Args: json.RawMessage(`{}`), At: good.At}); err != nil {
				t.Errorf("check: the schema requires nothing, and still: %v", err)
			}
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
