// Package coretest holds the tests that every adapter has to pass.
// That shared test is what makes a swap safe.
package coretest

import (
	"context"
	"errors"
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
	save := func(n core.Note) int64 {
		t.Helper()
		id, err := m.Save(ctx, n)
		if err != nil {
			t.Fatalf("save %q: %v", n.Text, err)
		}
		return id
	}
	search := func(q string, limit int) []core.Note {
		t.Helper()
		notes, err := m.Search(ctx, q, limit)
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		return notes
	}

	key := save(core.Note{Text: "The spare key is under the flowerpot", At: at})
	wifi := save(core.Note{Text: "The router is behind the TV", Pinned: true, At: at})

	// Found by word, by word ending, and with characters that mean something to a database.
	for _, q := range []string{"flowerpot", "where are my spare keys?", `key" OR * ') --`} {
		got := search(q, 5)
		if len(got) != 1 || got[0].ID != key {
			t.Fatalf("search %q: got %v, want only note %d", q, got, key)
		}
	}
	if got := search("flowerpot", 5)[0]; got.Text != "The spare key is under the flowerpot" || got.Pinned || !got.At.Equal(at) {
		t.Fatalf("the note came back changed: %+v", got)
	}

	// Small words alone, or nothing at all, find nothing.
	for _, q := range []string{"what is my shoe size?", "where is the", "", "?!"} {
		if got := search(q, 5); len(got) != 0 {
			t.Fatalf("search %q: got %v, want nothing", q, got)
		}
	}

	pinned, err := m.Pinned(ctx)
	if err != nil || len(pinned) != 1 || pinned[0].ID != wifi || !pinned[0].Pinned {
		t.Fatalf("pinned: got %v, %v, want only note %d", pinned, err, wifi)
	}

	for range 3 {
		save(core.Note{Text: "Buy lamp oil", At: at})
	}
	if got := search("lamp", 2); len(got) != 2 {
		t.Fatalf("limit 2: got %d notes", len(got))
	}

	// The same key twice is one note. Different keys, and no key, are different notes.
	first := save(core.Note{Text: "Water the ferns", Key: "a", At: at})
	if again := save(core.Note{Text: "Water the ferns", Key: "a", At: at}); again != first {
		t.Fatalf("same key: got note %d, want %d again", again, first)
	}
	if other := save(core.Note{Text: "Water the ferns", Key: "b", At: at}); other == first {
		t.Fatal("another key: got the same note")
	}
	if got := search("ferns", 5); len(got) != 2 {
		t.Fatalf("two keys, three saves: got %d notes, want 2", len(got))
	}

	// A title is one more way to find a note. Setting it does not change the note.
	untitled, err := m.Untitled(ctx, 2)
	if err != nil || len(untitled) != 2 || untitled[0].ID != key || untitled[0].Text != "The spare key is under the flowerpot" {
		t.Fatalf("untitled: got %v, %v, want 2 notes, first %d", untitled, err, key)
	}
	for _, title := range []string{"garden", "locked out door"} { // the second replaces the first
		if err := m.SetTitle(ctx, key, title); err != nil {
			t.Fatalf("set title: %v", err)
		}
	}
	if got := search("who locked the door?", 5); len(got) != 1 || got[0].ID != key || got[0].Text != "The spare key is under the flowerpot" {
		t.Fatalf("search by title: got %v, want only note %d", got, key)
	}
	if got := search("garden", 5); len(got) != 0 {
		t.Fatalf("an old title is still found: %v", got)
	}
	if err := m.SetTitle(ctx, wifi, ""); err != nil {
		t.Fatalf("empty title: %v", err)
	}
	if untitled, err = m.Untitled(ctx, 1); err != nil || len(untitled) != 1 || untitled[0].ID == key || untitled[0].ID == wifi {
		t.Fatalf("untitled after two titles: got %v, %v", untitled, err)
	}
	if err := m.SetTitle(ctx, 1<<40, "nothing"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("title for no note: got %v, want ErrNotFound", err)
	}

	if err := m.Delete(ctx, key); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := search("flowerpot locked", 5); len(got) != 0 {
		t.Fatalf("a deleted note is still found: %v", got)
	}
	if err := m.Delete(ctx, key); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("second delete: got %v, want ErrNotFound", err)
	}
}

// Model checks a core.Model that is reachable and working.
func Model(t *testing.T, m core.Model) {
	t.Helper()
	text, err := m.Complete(t.Context(), "Reply with one word.", "Say hello.")
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if strings.TrimSpace(text) == "" {
		t.Fatal("complete: got an empty answer and no error")
	}
	if _, err := m.Complete(t.Context(), "Reply with one word.", "Say hello.", "Hello.", "Now say goodbye."); err != nil {
		t.Fatalf("complete with what was said before: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Complete(ctx, "", "Say hello."); err == nil {
		t.Fatal("complete: a cancelled call must return an error")
	}
}

// FakeMemory keeps notes in a slice. It is for tests, and it passes Memory too.
type FakeMemory struct {
	notes  []core.Note
	titles map[int64]string
	last   int64
}

func (f *FakeMemory) Save(_ context.Context, n core.Note) (int64, error) {
	for _, old := range f.notes {
		if n.Key != "" && n.Key == old.Key {
			return old.ID, nil
		}
	}
	f.last++
	n.ID = f.last
	f.notes = append(f.notes, n)
	return n.ID, nil
}

func (f *FakeMemory) Search(_ context.Context, question string, limit int) ([]core.Note, error) {
	var found []core.Note
	for _, n := range f.notes {
		text := strings.ToLower(n.Text + " " + f.titles[n.ID])
		hit := slices.ContainsFunc(core.Words(question), func(w string) bool {
			return strings.Contains(text, strings.TrimSuffix(w, "s"))
		})
		if hit && len(found) < limit {
			found = append(found, n)
		}
	}
	return found, nil
}

func (f *FakeMemory) Pinned(context.Context) ([]core.Note, error) {
	var found []core.Note
	for _, n := range f.notes {
		if n.Pinned {
			found = append(found, n)
		}
	}
	return found, nil
}

func (f *FakeMemory) Untitled(_ context.Context, limit int) ([]core.Note, error) {
	var found []core.Note
	for _, n := range f.notes {
		if _, ok := f.titles[n.ID]; !ok && len(found) < limit {
			found = append(found, n)
		}
	}
	return found, nil
}

func (f *FakeMemory) SetTitle(_ context.Context, id int64, title string) error {
	if !slices.ContainsFunc(f.notes, func(n core.Note) bool { return n.ID == id }) {
		return core.ErrNotFound
	}
	if f.titles == nil {
		f.titles = map[int64]string{}
	}
	f.titles[id] = title
	return nil
}

func (f *FakeMemory) Delete(_ context.Context, id int64) error {
	for i, n := range f.notes {
		if n.ID == id {
			f.notes = slices.Delete(f.notes, i, i+1)
			return nil
		}
	}
	return core.ErrNotFound
}
