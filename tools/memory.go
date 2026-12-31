// Package tools holds what the assistant can do. Every tool is one small type, and passes coretest.Tool.
package tools

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Remember keeps the person's own words. The model doesn't rewrite them, because it might change a number.
type Remember struct{ Memory core.Memory }

func (Remember) About() core.About {
	return core.About{
		Name:   "remember",
		What:   "Keep something that the person wants to find again later.",
		Starts: []string{"remember that", "remember to", "remember", "հիշիր, որ", "հիշիր որ", "հիշիր", "запомни, что", "запомни что", "запомни"},
		Examples: []string{"don't let me forget that the lamp is in the attic", "note this down: the code is on the box",
			"write down that I paid the plumber", "keep in mind that they close early", "save this for later", "add this to my notes",
			"please keep this: the wifi name is on the router", "here is something to look up later: the shop moved to the main street",
			"for my records: the roof was repaired in May", "store this fact, my passport number ends with 44"},
		Others: []string{"what do you do with my notes?", "is your memory any good?", "I can't remember his name", "I lost my notebook",
			"can you delete things that you know?", "can you store pictures?"},
		Offer: "Should I save that?",
		Keeps: true,
		Verbs: []string{"note", "noted", "save", "saved", "store", "stored", "record", "recorded", "log", "logged", "remember", "keep that in mind",
			"keep it in mind", "keep this in mind", "write it down", "write that down", "written it down", "added it", "added that", "added this", "make a note", "jotted"},
	}
}

// Fits is about messages that nobody asked a tool for by name: a question is nothing to keep,
// unless it is a polite way to ask for it.
func (Remember) Fits(text string) bool { return !core.IsQuestion(text) || core.Polite(text) }

func (r Remember) Check(_ context.Context, c core.Call) (string, error) {
	text := r.text(c)
	if text == "" {
		return "", core.ErrEmpty
	}
	if utf8.RuneCountInString(text) > core.MaxText {
		return "", core.ErrTooLong
	}
	return "Remember: " + text, nil
}

func (r Remember) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	return keep(ctx, r.Memory, core.Item{Kind: core.Note, Text: r.text(c), At: c.At, Key: c.Key})
}

func (r Remember) text(c core.Call) string {
	text := strings.TrimSpace(c.Text)
	if rest, ok := core.After(text, r.About().Starts); ok {
		first, size := utf8.DecodeRuneInString(rest)
		text = string(unicode.ToUpper(first)) + rest[size:]
	}
	return text
}

func keep(ctx context.Context, m core.Memory, i core.Item) (core.Outcome, error) {
	id, err := m.Save(ctx, i)
	return core.Outcome{Text: fmt.Sprintf("Saved as %d. Undo: /forget_%d", id, id), Final: true, Saved: id}, err
}

// Pin keeps a text that goes along with every message.
type Pin struct{ Memory core.Memory }

func (Pin) About() core.About {
	return core.About{Name: "pin", What: "Keep something, and let the model read it with every message."}
}

func (p Pin) Check(ctx context.Context, c core.Call) (string, error) {
	return Remember{p.Memory}.Check(ctx, c)
}

func (p Pin) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	return keep(ctx, p.Memory, core.Item{Kind: core.Pinned, Text: strings.TrimSpace(c.Text), At: c.At, Key: c.Key})
}

// Find lists what is in memory, without the model.
type Find struct {
	Memory core.Memory
	Kinds  []string
}

func (Find) About() core.About {
	return core.About{Name: "find", What: "List what is in memory about a word, like /find lamp."}
}

func (Find) Check(_ context.Context, c core.Call) (string, error) {
	if len(core.Words(c.Text)) == 0 {
		return "", errors.New("put a word after it, like this: /find lamp")
	}
	return "Look for " + c.Text, nil
}

func (f Find) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	found, err := f.Memory.Search(ctx, c.Text, 20, f.Kinds...)
	if err != nil {
		return core.Outcome{}, err
	}
	return core.Outcome{Text: lines(found, "Nothing in memory about that."), Final: true}, nil
}

// Forget deletes one item. The person has to name it by its number.
type Forget struct{ Memory core.Memory }

func (Forget) About() core.About {
	return core.About{Name: "forget", What: "Delete something from memory by its number, like /forget 12."}
}

func (Forget) Check(_ context.Context, c core.Call) (string, error) {
	if _, err := strconv.ParseInt(c.Text, 10, 64); err != nil {
		return "", errors.New("put the number after it, like this: /forget 12")
	}
	return "Forget " + c.Text, nil
}

func (f Forget) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	id, _ := strconv.ParseInt(c.Text, 10, 64)
	err := f.Memory.Delete(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		return core.Outcome{Text: fmt.Sprintf("There is no %d in memory.", id), Final: true}, nil
	}
	return core.Outcome{Text: fmt.Sprintf("Forgotten: %d.", id), Final: true, Gone: id}, err
}

func lines(items []core.Item, none string) string {
	if len(items) == 0 {
		return none
	}
	var all []string
	for _, i := range items {
		all = append(all, i.String())
	}
	return strings.Join(all, "\n")
}
