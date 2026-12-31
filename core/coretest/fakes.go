package coretest

import (
	"bytes"
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core"
)

// FakeMemory keeps items in a slice. It is for tests, and it passes Memory too.
type FakeMemory struct {
	items []core.Item
	last  int64
}

func (f *FakeMemory) Save(_ context.Context, i core.Item) (int64, error) {
	for _, old := range f.items {
		if i.Key != "" && i.Key == old.Key {
			return old.ID, nil
		}
	}
	f.last++
	i.ID = f.last
	f.items = append(f.items, i)
	return i.ID, nil
}

func (f *FakeMemory) Search(_ context.Context, question string, limit int, kinds ...string) ([]core.Item, error) {
	var found []core.Item
	for _, i := range f.items {
		hit := slices.ContainsFunc(core.Words(question), func(w string) bool {
			return strings.Contains(strings.ToLower(i.Text), strings.TrimSuffix(w, "s"))
		})
		if hit && slices.Contains(kinds, i.Kind) && len(found) < limit {
			found = append(found, i)
		}
	}
	return found, nil
}

func (f *FakeMemory) List(_ context.Context, kind string) ([]core.Item, error) {
	var found []core.Item
	for _, i := range f.items {
		if i.Kind == kind {
			found = append(found, i)
		}
	}
	slices.SortStableFunc(found, func(a, b core.Item) int { return a.At.Compare(b.At) })
	return found, nil
}

func (f *FakeMemory) Delete(_ context.Context, id int64) error {
	before := len(f.items)
	f.items = slices.DeleteFunc(f.items, func(i core.Item) bool { return i.ID == id })
	if len(f.items) == before {
		return core.ErrNotFound
	}
	return nil
}

// FakeLog keeps entries in a slice. It is for tests, and it passes Log too.
type FakeLog struct {
	mu      sync.Mutex
	entries []core.Entry
}

func (f *FakeLog) Write(e core.Entry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, e)
	return nil
}

func (f *FakeLog) Forget(i core.Item) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	before := len(f.entries)
	f.entries = slices.DeleteFunc(f.entries, core.Erasing(i))
	return before - len(f.entries), nil
}

func (f *FakeLog) Entries() []core.Entry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.entries)
}

// FakeTalks keeps conversations in a map. It is for tests, and it passes Talks too.
type FakeTalks struct {
	mu     sync.Mutex
	states map[string][]byte
	ids    []string // the newest first
}

func (f *FakeTalks) Talk(_ context.Context, id string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[id], nil
}

func (f *FakeTalks) SaveTalk(ctx context.Context, id string, was, state []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !bytes.Equal(f.states[id], was) {
		return core.ErrChanged
	}
	f.ids = slices.DeleteFunc(f.ids, func(old string) bool { return old == id })
	if delete(f.states, id); state == nil {
		return nil
	}
	if f.states == nil {
		f.states = map[string][]byte{}
	}
	f.states[id], f.ids = state, append([]string{id}, f.ids...)
	return nil
}

func (f *FakeTalks) Talks(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ids), nil
}

// FakeModel answers with a function.
type FakeModel func(p core.Prompt) (core.Message, error)

func (f FakeModel) Next(_ context.Context, p core.Prompt) (core.Message, error) { return f(p) }

// FakeMeaning knows a few words that mean about the same. It is for tests, and it passes Meaning too.
type FakeMeaning struct {
	Err   error
	Calls int
	Name  string
}

var same = [][]string{{"key", "locked", "door"}, {"cat", "vet", "sick"}, {"server", "machine", "disk"}, {"remind", "alarm", "tomorrow"}, {"hi", "thanks", "joke"}}

func (f *FakeMeaning) ID(core.TextKind) string { return "fake" + f.Name }

func (f *FakeMeaning) Vectors(ctx context.Context, _ core.TextKind, texts ...string) ([][]float32, error) {
	f.Calls++
	if err := cmp.Or(f.Err, ctx.Err()); err != nil {
		return nil, err
	}
	var all [][]float32
	for _, text := range texts {
		v := make([]float32, len(same)+64)
		for _, w := range core.Words(text) {
			w = strings.TrimSuffix(w, "s")
			group := slices.IndexFunc(same, func(g []string) bool { return slices.Contains(g, w) })
			if group < 0 {
				sum := 0
				for _, r := range w {
					sum = sum*31 + int(r)
				}
				group = len(same) + (sum%64+64)%64
			}
			v[group] = 1
		}
		n := float32(0)
		for _, x := range v {
			n += x * x
		}
		if n == 0 {
			v[len(v)-1], n = 1, 1
		}
		for i := range v {
			v[i] /= float32(math.Sqrt(float64(n)))
		}
		all = append(all, v)
	}
	return all, nil
}

// Grows is a model that watches another one: every prompt has to begin with all of the one before,
// answer included. A server that keeps what it has read then reads only what is new.
// Changed counts the times that it did not, which should happen only when a conversation got too long.
type Grows struct {
	Model   core.Model
	Changed int
	Read    int // bytes that a server has to read, if it can only go on from the very end
	seen    []core.Message
}

func (g *Grows) Next(ctx context.Context, p core.Prompt) (core.Message, error) {
	same := len(p.Messages) > len(g.seen)
	for i := range g.seen {
		same = same && equal(p.Messages[i], g.seen[i])
	}
	start := len(g.seen)
	if !same {
		g.Changed++
		start = 0
		g.Read += len(p.System)
	}
	for _, m := range p.Messages[start:] {
		g.Read += len(m.Text)
	}
	m, err := g.Model.Next(ctx, p)
	m.Role = core.FromModel
	g.seen = append(slices.Clone(p.Messages), m)
	return m, err
}

func equal(a, b core.Message) bool {
	return a.Role == b.Role && a.Text == b.Text && a.ID == b.ID && len(a.Calls) == len(b.Calls)
}

// Turns checks the order of a conversation. The person has the last word and never two in a row.
// The model can have two, because a reminder comes after whatever was said before.
func Turns(t *testing.T, messages []core.Message) {
	t.Helper()
	for i, m := range messages {
		last := i == len(messages)-1
		if m.Role == core.FromModel && last || m.Role == core.FromPerson && !last && messages[i+1].Role != core.FromModel {
			t.Errorf("message %d of %d is from %s: %+v", i, len(messages), m.Role, messages)
			return
		}
	}
}
