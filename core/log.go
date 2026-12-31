package core

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

// Log keeps whole conversations, so that a person can look up later why an answer was bad.
// The harness only writes it: no answer comes from it. Every implementation must pass coretest.Log.
type Log interface {
	Write(e Entry) error
	// Forget takes out all that Erasing says about an item, and returns how many entries those were.
	Forget(i Item) (gone int, err error)
}

// Entry is one message of the person with all that came of it, or something that the program said unasked.
type Entry struct {
	At      time.Time `json:"at"`
	Talk    string    `json:"talk,omitempty"`   // the same for a whole conversation
	Number  int       `json:"number,omitempty"` // of the message in it
	Sees    int       `json:"sees,omitempty"`   // the oldest message that the model still had in view for this one
	Said    string    `json:"said,omitempty"`
	Read    string    `json:"read,omitempty"` // what the model got for it, with what went along from memory
	Steps   []Step    `json:"steps,omitempty"`
	Answer  string    `json:"answer"`
	Items   []int64   `json:"items,omitempty"` // from memory, or put there
	Seconds float64   `json:"seconds"`
	Version string    `json:"version,omitempty"` // of the program, which stands for its rules and tools
}

// Step is one thing that happened on the way to an answer. It is one of these five.
type Step struct {
	// What the program would have chosen, by the meaning of the message.
	Picked string `json:"picked,omitempty"`
	Sure   bool   `json:"sure,omitempty"`

	// What a model wrote, before the program changed anything about it.
	Model   string  `json:"model,omitempty"`
	Wrote   string  `json:"wrote,omitempty"`
	Calls   []Asked `json:"calls,omitempty"`
	Failed  string  `json:"failed,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`

	// What became of a call.
	Tool string `json:"tool,omitempty"`
	By   string `json:"by,omitempty"`  // who chose it: person, program or model
	How  string `json:"how,omitempty"` // ran, refused, skipped, or asked, which means that the person got a question
	Said string `json:"said,omitempty"`

	// What the person got from the program before this message, and the model now sees too.
	Told string `json:"told,omitempty"`

	// What the program told the model about its answer.
	Remark string `json:"remark,omitempty"`
}

// Asked is a call as the model made it.
type Asked struct {
	Tool string `json:"tool"`
	Args any    `json:"args,omitempty"`
}

const maxLogged = 4000 // bytes of what a tool said

func (b By) String() string { return [...]string{"person", "program", "model"}[b] }

// step adds to the entry of the message that is being answered.
func (a *Agent) step(s Step) { a.entry.Steps = append(a.entry.Steps, s) }

func (a *Agent) called(c Call, how, said string) {
	if len(said) > maxLogged {
		said = cut(said, maxLogged) + " (and more)"
	}
	a.step(Step{Tool: c.Tool, By: c.By.String(), How: how, Said: said})
}

func (a *Agent) wrote(m Message, err error, took time.Duration) {
	s := Step{Model: a.traits.Name, Wrote: m.Text, Seconds: seconds(took)}
	if s.Model == "" {
		s.Model = "without a name"
	}
	if err != nil {
		s.Failed = err.Error()
	}
	for _, c := range m.Calls {
		one := Asked{Tool: c.Tool}
		if json.Unmarshal(c.Args, &one.Args) != nil {
			one.Args = string(c.Args) // a model can write anything
		}
		s.Calls = append(s.Calls, one)
	}
	a.step(s)
}

// write is for the log alone. A disk that is full is no reason to lose the answer.
func (a *Agent) write(e Entry) {
	if a.Log == nil {
		return
	}
	e.Version = a.Version
	if err := a.Log.Write(e); err != nil {
		log.Print("not logged: ", err)
	}
}

func seconds(d time.Duration) float64 { return float64(d.Round(100*time.Millisecond)) / 1e9 }

// Erasing returns what decides whether an entry has to go with an item. It wants the entries in their order.
// An entry goes if it has the item or its words in it. So does one for which the model still had such an entry
// in view, because it can have said the same in other words, and nobody could find that.
func Erasing(i Item) func(Entry) bool {
	says, newest := mentions(i.Text), map[string]int{}
	return func(e Entry) bool {
		if slices.Contains(e.Items, i.ID) || says(e.words()) {
			newest[e.Talk] = e.Number
			return true
		}
		return e.Talk != "" && e.Sees > 0 && newest[e.Talk] >= e.Sees
	}
}

func (e Entry) words() string {
	all := []string{e.Said, e.Read, e.Answer}
	for _, s := range e.Steps {
		all = append(all, s.Wrote, s.Said, s.Told, s.Remark)
		for _, c := range s.Calls {
			all = append(all, fmt.Sprint(c.Args))
		}
	}
	return strings.Join(all, "\n")
}

const enough = 8 // so many words in a row are no accident, also if the rest was cut off or changed

// mentions returns what says whether a text has the words of another one in it. Case, punctuation and
// line breaks don't count.
func mentions(what string) func(text string) bool {
	words := plain(what)
	n := min(enough, len(words))
	if n == 0 {
		return func(text string) bool { return what != "" && strings.Contains(text, what) }
	}
	starts := map[string][][]string{} // the parts by their first word, because there can be years of texts to go through
	for i := range len(words) - n + 1 {
		starts[words[i]] = append(starts[words[i]], words[i:i+n])
	}
	return func(text string) bool {
		words := plain(text)
		for i := range len(words) - n + 1 {
			for _, part := range starts[words[i]] {
				if slices.Equal(words[i:i+n], part) {
					return true
				}
			}
		}
		return false
	}
}
