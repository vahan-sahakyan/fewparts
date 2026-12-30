package core

import (
	"context"
	"sync"
)

// Meaning turns texts into vectors that are one long. Texts that mean about the same get vectors that
// are near each other, also when they share no word. Every implementation must pass coretest.Meaning.
type Meaning interface {
	Vectors(ctx context.Context, kind TextKind, texts ...string) ([][]float32, error)
	ID() string // vectors with another ID can't be compared
}

type TextKind int

const (
	Text     TextKind = iota // something to find
	Question                 // what to find it with
)

// Near is 1 for the same meaning and about 0 for two texts that have nothing to do with each other.
func Near(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var sum float32
	for i := range a {
		sum += a[i] * b[i]
	}
	return float64(sum)
}

// Picker chooses the tool that a message is for. Nil means that it is for none.
type Picker interface {
	Pick(ctx context.Context, text string, tools []Tool) (Tool, error)
}

// ByMeaning picks the tool with the example that is nearest to the message.
// A guess can be wrong, so a tool that has examples has to be harmless, easy to undo, or ask first.
type ByMeaning struct {
	Meaning Meaning
	Least   float64 // how near an example has to be

	mu       sync.Mutex
	examples map[string][]float32
}

// This is what people say when they want to talk. If one of these is nearer, no tool is meant.
var smallTalk = []string{"hi, good morning", "great, thank you", "that's funny", "I slept badly", "how do airplanes fly?",
	"how many people live in France?", "how do I cook rice?", "what do you think about that?", "my brother has a new job",
	"where did I put my glasses?", "what did I say about the trip?"}

func (b *ByMeaning) Pick(ctx context.Context, text string, tools []Tool) (Tool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	texts := append([]string{}, smallTalk...)
	for _, t := range tools {
		texts = append(texts, t.About().Examples...)
	}
	var unknown []string
	for _, t := range texts {
		if b.examples[t] == nil {
			unknown = append(unknown, t)
		}
	}
	// The examples count as questions too, because they are compared with a message and not with a note.
	vectors, err := b.Meaning.Vectors(ctx, Question, append([]string{text}, unknown...)...)
	if err != nil {
		return nil, err
	}
	if b.examples == nil {
		b.examples = map[string][]float32{}
	}
	for i, t := range unknown {
		b.examples[t] = vectors[i+1]
	}

	nearest := func(examples []string) (best float64) {
		for _, e := range examples {
			best = max(best, Near(vectors[0], b.examples[e]))
		}
		return best
	}
	var picked Tool
	best := max(b.Least, nearest(smallTalk))
	for _, t := range tools {
		if n := nearest(t.About().Examples); n > best {
			picked, best = t, n
		}
	}
	return picked, nil
}
