package core

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Meaning turns texts into vectors that are one long. Texts that mean about the same get vectors that
// are near each other, also when they share no word. Every implementation must pass coretest.Meaning.
type Meaning interface {
	Vectors(ctx context.Context, kind TextKind, texts ...string) ([][]float32, error)
	ID(kind TextKind) string // changes with everything that changes the vectors of this kind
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
	Weigh(ctx context.Context, text string, tools []Tool) (Weight, error)
}

// Weight says what else a message is like, next to the tools.
type Weight struct {
	Small   bool    // it is nearly the same as "thank you" or "good morning", so there is nothing in it
	General float64 // how near it is to something that isn't about this person, see Agent.recall
}

// ByMeaning picks the tool with the example that is nearest to the message, unless something that is
// for no tool is as near. If the two are close, the person gets asked. A guess can still be wrong,
// so a tool that has examples has to be harmless, easy to undo, or ask first.
type ByMeaning struct {
	Meaning Meaning
	Least   float64 // how near an example has to be
	Margin  float64 // and how much nearer than all that is for no tool, to be sure
	Unsure  float64 // how much farther it may be and still be worth a question

	// Examples makes the vectors of the examples, for example out of a file, so that a start is quick.
	// No message goes there. If it is nil, Meaning makes them.
	Examples Meaning

	mu       sync.Mutex
	examples map[string][]float32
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

// courtesies have nothing in them. A message has to be short, and nearly the same as one of them.
var courtesies = []string{"good morning", "hi there", "thank you very much", "great, thanks", "good night, bye", "you are welcome", "all right, never mind", "ha, that's funny"}

const nearlySame, fewWords = 0.6, 4

// Weigh compares a message with what isn't about this person: with the tools, and with small talk if it is no question.
func (b *ByMeaning) Weigh(ctx context.Context, text string, tools []Tool) (Weight, error) {
	_, tool, other, err := b.Nearest(ctx, text, tools)
	if err != nil {
		return Weight{}, err
	}
	if IsQuestion(text) {
		return Weight{General: tool}, nil
	}
	courtesy, err := b.Courtesy(ctx, text)
	return Weight{Small: courtesy >= nearlySame, General: max(tool, other)}, err
}

// Courtesy says how near a short message is to "thank you" and the like.
func (b *ByMeaning) Courtesy(ctx context.Context, text string) (float64, error) {
	if len(strings.Fields(text)) > fewWords {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.learn(ctx, courtesies); err != nil {
		return 0, err
	}
	message, err := b.Meaning.Vectors(ctx, Question, text)
	if err != nil {
		return 0, err
	}
	return b.nearest(message[0], courtesies), nil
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
	_, err := b.Courtesy(ctx, "hello")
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
	vectors, err := b.Meaning.Vectors(ctx, Question, text)
	if err != nil {
		return nil, 0, 0, err
	}
	message := vectors[0]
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
	from := b.Examples
	if from == nil {
		from = b.Meaning
	}
	for some := range slices.Chunk(missing, 8) {
		vectors, err := from.Vectors(ctx, Question, some...)
		if err != nil {
			return err
		}
		for i, t := range some {
			b.examples[t] = vectors[i]
		}
	}
	return nil
}
