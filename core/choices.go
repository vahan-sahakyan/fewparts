package core

import (
	"crypto/rand"
	"strings"
)

// Answer is what the person gets for a message.
type Answer struct {
	Text    string   // all of it, for a way in that has nothing but text
	Choices []Choice // what the person can answer to it, for a way in that has buttons or a menu. They may always type instead
	Charts  []Chart  // for a way in that can show them. Text has them in words, and Parts leaves those out
	typed   string   // the part of Text that says how to type what Choices offers
	spoken
}

// spoken is what the model and the tools contributed to an answer, word for word.
type spoken struct {
	words string
	raw   []output
}

// output is what a tool said about the world outside, see About.Outside.
type output struct {
	head, text string
	chart      *Chart // text says the same as this
	failed     bool
	why        string // see Outcome.Why
	by         string // the tool
}

// Part is a piece of an answer, for a way in that can show more than plain text.
type Part struct {
	Text string
	Kind Kind
}

// Kind says where a Part is from.
type Kind int

const (
	Plain   Kind = iota // from the program
	Written             // from the model. It may be Markdown
	Printed             // from a command, a file or whatever else a tool has read
)

// Parts is the whole Text, or the Short one, in pieces, without what the Charts show.
func (a Answer) Parts(short bool) (all []Part) {
	rest, words, raw := a.Text, a.words, a.raw
	if short {
		rest = a.Short()
	}
	add := func(text string, kind Kind) {
		if text != "" {
			all = append(all, Part{text, kind})
		}
	}
	for {
		w, o := -1, -1
		if words != "" {
			w = strings.Index(rest, words)
		}
		if len(raw) > 0 {
			o = strings.Index(rest, raw[0].head+raw[0].text)
		}
		switch {
		case w >= 0 && (o < 0 || w < o):
			add(rest[:w], Plain)
			add(words, Written)
			rest, words = rest[w+len(words):], ""
		case o >= 0 && raw[0].chart != nil:
			add(strings.TrimRight(rest[:o], "\n"), Plain)
			if rest, raw = rest[o+len(raw[0].text):], raw[1:]; len(all) == 0 {
				rest = strings.TrimLeft(rest, "\n")
			}
		case o >= 0:
			o += len(raw[0].head)
			add(rest[:o], Plain)
			add(raw[0].text, Printed)
			rest, raw = rest[o+len(raw[0].text):], raw[1:]
		default:
			add(rest, Plain)
			return all
		}
	}
}

// Short is the Text for a way in that shows the Choices.
func (a Answer) Short() string {
	i := strings.LastIndex(a.Text, a.typed)
	if a.typed == "" || i < 0 {
		return a.Text
	}
	return strings.TrimRight(a.Text[:i], " \n") + a.Text[i+len(a.typed):]
}

// Choice is one answer that fits. Whoever takes it sends an Input with the same Text and To.
type Choice struct {
	Label string // for the person
	Text  string
	To    string // the question that it answers. Empty if it is a command, which means the same at any time
}

// OneOf is an Unclear that has only a few answers.
type OneOf struct {
	Unclear
	Answers []string
}

func (o OneOf) Unwrap() error { return o.Unclear }

const (
	yesOrNo     = " Answer yes or no."
	yesOrAlways = " Answer yes, no, or always, if exactly this never needs a yes again."
	yesSaves    = " /yes saves it."
)

// choices finds out what the person can answer to a text.
func (a *Agent) choices(text string) Answer {
	answer := Answer{Text: text, spoken: a.spoken}
	for _, o := range a.raw {
		if o.chart != nil {
			answer.Charts = append(answer.Charts, *o.chart)
		}
	}
	switch o := a.offer; {
	case o != nil && o.id == "": // it is new, so the text asks for it
		o.id = rand.Text()
		choose := func(label, text string) {
			answer.Choices = append(answer.Choices, Choice{Label: label, Text: text, To: o.id})
		}
		if o.done {
			answer.typed = yesSaves
			choose("Save it", "yes")
			break
		}
		answer.typed = yesOrNo
		choose("Yes", "yes")
		choose("No", "no")
		if o.allows() {
			answer.typed = yesOrAlways
			choose("Always allow exactly this", "always")
		}
	case a.asked != nil && a.asked.id == "" && len(a.asked.answers) > 0:
		a.asked.id = rand.Text()
		for _, text := range a.asked.answers {
			answer.Choices = append(answer.Choices, Choice{Label: text, Text: text, To: a.asked.id})
		}
	case len(a.undo) == 1 && strings.Contains(text, undoing(a.undo[0])): // with several, each one stands where it belongs
		answer.typed = undoing(a.undo[0])
		answer.Choices = []Choice{{Label: "Undo", Text: a.undo[0]}}
	}
	return answer
}

func undoing(command string) string { return "Undo: " + command }

// Open says whether a question still waits for its answer, in any conversation. It doesn't after an answer,
// another question there, a fresh start or a restart.
func (a *Agent) Open(question string) bool {
	a.turn.Lock()
	defer a.turn.Unlock()
	return a.asking(question) != nil
}

// asking finds the conversation in which a question waits.
func (a *Agent) asking(question string) *conversation {
	for _, c := range a.open {
		if question != "" && (c.offer != nil && c.offer.id == question || c.asked != nil && c.asked.id == question) {
			return c
		}
	}
	return nil
}

// allows says whether the person may say "always".
func (o *offer) allows() bool {
	w, ok := o.tool.(Allower)
	return ok && o.in == nil && w.Allowable(o.call)
}
