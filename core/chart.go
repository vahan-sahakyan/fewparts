package core

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// Chart is what a tool can show in place of many numbers. It is the data and not a picture, because some messengers
// draw charts themselves, and the others can get a picture of it. See package draw.
type Chart struct {
	Title string
	Unit  string // of all values. It may be empty
	Line  bool   // the rows are steps in time, in their order. Otherwise they are things to compare, and get bars
	Names []string
	Rows  []Row  // each one has as many values as there are Names
	Note  string // stands below it, if the program changed something about the numbers
}

type Row struct {
	Label  string
	Values []float64
}

// Words is the same without a picture, for a way in that can't show one, and for the log.
func (c Chart) Words() string {
	text := c.Title
	if c.Unit != "" {
		text += " (" + c.Unit + ")"
	}
	for _, r := range c.Rows {
		var values []string
		for i, v := range r.Values {
			value := Number(v)
			if len(r.Values) > 1 {
				value = c.Names[i] + " " + value
			}
			values = append(values, value)
		}
		text += "\n" + r.Label + ": " + strings.Join(values, ", ")
	}
	if c.Note != "" {
		text += "\n" + c.Note
	}
	return text
}

// Number writes a value for a person: 1,284 or 12.5.
func Number(v float64) string {
	text := strconv.FormatFloat(math.Abs(v), 'f', -1, 64)
	whole, rest, _ := strings.Cut(text, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if rest != "" {
		whole += "." + rest
	}
	if v < 0 {
		whole = "-" + whole
	}
	return whole
}

// Seen is a text in a conversation that the model didn't write: a message of the person, something from memory, or what
// a tool said.
type Seen struct {
	Text  string
	Tool  string // that said it. Empty for the person and for memory
	Asked string // what the model wrote to get it. A tool can repeat that, and then it is the model's own again
}

// seen returns all of them that the model has in view, and what tools showed the person before that. What the tool itself
// said doesn't count, because it may have repeated a wrong call.
func (t *talk) seen(but string) (all []Seen) {
	for _, turn := range append(slices.Clone(t.old), t.turns...) {
		for _, s := range turn.shown {
			if s.Tool != but {
				all = append(all, s)
			}
		}
	}
	for _, turn := range t.turns {
		if turn.said != "" {
			all = append(all, Seen{Text: turn.said})
		}
		calls := map[string]Call{}
		for i, m := range turn.messages {
			switch {
			case i == 0 && m.Role == FromPerson: // behind their words, the program has put what was in memory
				if _, added, ok := strings.Cut(m.Text, "\n\n(From the program, not from the person: "); ok {
					_, items, _ := strings.Cut(added, "\n")
					all = append(all, Seen{Text: items})
				}
			case m.Role == FromModel:
				for _, c := range m.Calls {
					calls[c.ID] = c
				}
			case m.Role == FromTool:
				c := calls[m.ID]
				_, text, _ := strings.Cut(notes.ReplaceAllString(m.Text, ""), "\n") // the first line repeats the call, and a note the answer
				if c.Tool != but {
					all = append(all, Seen{Text: text, Tool: c.Tool, Asked: string(c.Args)})
				}
			}
		}
	}
	return all
}
