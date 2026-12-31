package core

import (
	"context"
	"slices"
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
// If it is not sure about a tool, the person gets asked.
type Picker interface {
	Pick(ctx context.Context, text string, tools []Tool) (tool Tool, sure bool, err error)
	Kind(ctx context.Context, text string) (Kind, error)
}

// Kind is what a person does with a message that is for no tool.
type Kind int

const (
	Telling  Kind = iota // something about their life, that may be worth finding again
	Asking               // for an answer, so what they told before may help
	Chatting             // "hi", "thank you": there is nothing in it
)

// ByMeaning picks the tool with the example that is nearest to the message, unless something that is
// for no tool is as near. If the two are close, the person gets asked. A guess can still be wrong,
// so a tool that has examples has to be harmless, easy to undo, or ask first.
type ByMeaning struct {
	Meaning Meaning
	Least   float64 // how near an example has to be
	Margin  float64 // and how much nearer than all that is for no tool, to be sure
	Unsure  float64 // how much farther it may be and still be worth a question

	// Doubt is how much nearer to asking or chatting a message has to be before it counts as that.
	// A fact that gets lost is worse than a request that is kept.
	Doubt float64

	mu       sync.Mutex
	examples map[string][]float32
	text     string // the last message, and its vector
	vector   []float32
}

// This is what people say when they want to talk. Every tool adds its own with About.Others.
var smallTalk = []string{"hi, good morning", "great, thank you", "that's funny", "I slept badly", "how do airplanes fly?",
	"how many people live in France?", "how do I cook rice?", "what do you think about that?", "my brother has a new job",
	"where did I put my glasses?", "what did I say about the trip?", "are you able to learn new things?", "who made you?"}

// SmallTalk is for no tool, whatever tools there are.
func SmallTalk() []string { return slices.Clone(smallTalk) }

func (b *ByMeaning) Pick(ctx context.Context, text string, tools []Tool) (Tool, bool, error) {
	tool, near, other, err := b.Nearest(ctx, text, tools)
	if err != nil {
		return nil, false, err
	}
	worth, sure := b.Judge(near, other)
	if tool == nil || !worth {
		return nil, false, nil
	}
	return tool, sure, nil
}

// Judge says whether a tool this near is worth a question, and whether it is even sure.
func (b *ByMeaning) Judge(near, other float64) (worth, sure bool) {
	return near >= b.Least && near-other > -b.Unsure, near >= b.Least && near-other > b.Margin
}

// kinds are examples for each Kind. None of them is about a tool.
var kinds = [...][]string{
	Telling: {"my brother has a new job", "I slept badly", "the film starts at eight", "the key is under the mat", "I like my coffee without sugar",
		"we met at noon yesterday", "I lost my notebook", "the neighbours are nice people", "she moved to Berlin last year", "I always forget her birthday",
		"it was cold on the train", "the plumber costs 50 an hour", "my bike is broken", "we need new tyres", "I have to get up early tomorrow, I hate it",
		"the shop is closed on Mondays"},
	Asking: {"tell me a joke", "suggest a film for tonight", "give me an idea for dinner", "translate this for me", "explain it in other words",
		"make it shorter", "write a poem about the sea", "list three cities in Italy", "what did I say about the trip", "how do I cook rice"},
	Chatting: {"hi, good morning", "great, thank you", "that's funny", "see you later, bye", "all right, never mind", "let's change the subject", "you are welcome", "oh, I see"},
}

// Kind goes by the nearest example.
func (b *ByMeaning) Kind(ctx context.Context, text string) (Kind, error) {
	near, err := b.Kinds(ctx, text)
	return b.Sort(near), err
}

// Sort chooses the kind, if this is how near a message is to each.
func (b *ByMeaning) Sort(near [3]float64) Kind {
	kind := Asking
	if near[Chatting] > near[Asking] {
		kind = Chatting
	}
	if near[kind]-near[Telling] <= b.Doubt {
		return Telling
	}
	return kind
}

// Kinds says how near a message is to each Kind.
func (b *ByMeaning) Kinds(ctx context.Context, text string) (near [3]float64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, examples := range kinds {
		if err := b.learn(ctx, examples); err != nil {
			return near, err
		}
	}
	message, err := b.message(ctx, text)
	if err != nil {
		return near, err
	}
	for kind, examples := range kinds {
		near[kind] = b.nearest(message, examples)
	}
	return near, nil
}

// message gets the vector of a message once, although it is compared twice.
func (b *ByMeaning) message(ctx context.Context, text string) ([]float32, error) {
	if b.vector == nil || b.text != text {
		vectors, err := b.Meaning.Vectors(ctx, Question, text)
		if err != nil {
			return nil, err
		}
		b.text, b.vector = text, vectors[0]
	}
	return b.vector, nil
}

func (b *ByMeaning) nearest(message []float32, examples []string) (best float64) {
	for _, e := range examples {
		best = max(best, Near(message, b.examples[e]))
	}
	return best
}

// Warm gets the vectors of all examples, so that the first message need not wait for them.
func (b *ByMeaning) Warm(ctx context.Context, tools []Tool) error {
	if _, _, err := b.Pick(ctx, "hello", tools); err != nil {
		return err
	}
	_, err := b.Kind(ctx, "hello")
	return err
}

// Nearest finds the nearest tool, and tells how near it and the nearest other thing are.
func (b *ByMeaning) Nearest(ctx context.Context, text string, tools []Tool) (picked Tool, near, other float64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	others := smallTalk
	var examples []string
	for _, t := range tools {
		if about := t.About(); len(about.Examples) > 0 {
			examples = append(examples, about.Examples...)
			others = append(others[:len(others):len(others)], about.Others...)
		}
	}
	if err := b.learn(ctx, append(examples, others...)); err != nil {
		return nil, 0, 0, err
	}
	// The examples count as questions too, because they are compared with a message and not with a note.
	message, err := b.message(ctx, text)
	if err != nil {
		return nil, 0, 0, err
	}
	other = b.nearest(message, others)
	for _, t := range tools {
		if f, ok := t.(Fitter); ok && !f.Fits(text) {
			continue
		}
		if n := b.nearest(message, t.About().Examples); n > near {
			picked, near = t, n
		}
	}
	return picked, near, other, nil
}

// learn gets the vectors that are missing, a few at a time, so that a slow machine
// keeps what it has done when it runs out of time.
func (b *ByMeaning) learn(ctx context.Context, texts []string) error {
	if b.examples == nil {
		b.examples = map[string][]float32{}
	}
	var missing []string
	for _, t := range texts {
		if b.examples[t] == nil {
			missing = append(missing, t)
		}
	}
	for some := range slices.Chunk(missing, 8) {
		vectors, err := b.Meaning.Vectors(ctx, Question, some...)
		if err != nil {
			return err
		}
		for i, t := range some {
			b.examples[t] = vectors[i]
		}
	}
	return nil
}
