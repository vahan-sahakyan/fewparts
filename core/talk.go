package core

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// A weak machine spends most of the wait on reading. A model server can keep what it has read,
// but only up to the first character that changed. So the conversation grows at its end only:
// what was sent stays exactly as it was, with everything that went along.
// When it gets too long, it is shortened a lot at once, and not a little every time.
//
// An item from memory goes along once, and not again while the conversation still has it.
type talk struct {
	turns  []turn
	before string  // what happened without the model since the last message
	saved  []int64 // the items that before tells about
}

const maxBefore = 300

type turn struct {
	said     string    // by the person, without what went along
	answer   string    // what the person got back
	messages []Message // exactly what the model saw and wrote
	items    []int64   // from memory, that the messages have in full
	own      int64     // the item that said became, see Agent.Keep
}

func (t *talk) begin(said, sent string, along []Item) {
	items := t.saved
	for _, i := range along {
		items = append(items, i.ID)
	}
	t.turns = append(t.turns, turn{said: said, items: items, messages: []Message{{Role: FromPerson, Text: sent}}})
	t.before, t.saved = "", nil
}

// fresh leaves out the items that the conversation already has.
func (t *talk) fresh(items []Item) []Item {
	var fresh []Item
	for _, i := range items {
		has := slices.Contains(t.saved, i.ID)
		for _, turn := range t.turns {
			has = has || turn.own == i.ID || slices.Contains(turn.items, i.ID)
		}
		if !has {
			fresh = append(fresh, i)
		}
	}
	return fresh
}

// forget drops what the conversation knows about an item, because the person wants it gone.
func (t *talk) forget(id int64) {
	t.turns = slices.DeleteFunc(t.turns, func(turn turn) bool { return turn.own == id || slices.Contains(turn.items, id) })
	if slices.Contains(t.saved, id) {
		t.before, t.saved = "", nil
	}
}

func (t *talk) add(m Message) {
	last := &t.turns[len(t.turns)-1]
	last.messages = append(last.messages, m)
}

func (t *talk) end(answer string) string {
	t.turns[len(t.turns)-1].answer = answer
	return answer
}

// meanwhile keeps a message that the model had no part in, for the next one that it gets.
func (t *talk) meanwhile(said string, o Outcome) {
	t.before = "Just before, I wrote: " + cut(said, maxBefore) + "\nThe answer was: " + cut(o.Text, maxBefore) + "\n\n"
	t.saved = nil
	if o.Saved != 0 && len(said) <= maxBefore {
		t.saved = []int64{o.Saved}
	}
}

func (t *talk) messages() []Message {
	var all []Message
	for _, turn := range t.turns {
		all = append(all, turn.messages...)
	}
	return all
}

// shorten brings a conversation that is longer than most bytes down to half of that. The person's
// words stay as long as they can. What went along goes, and answers keep their first sentence.
func (t *talk) shorten(most int) {
	size := func() (n int) {
		for _, m := range t.messages() {
			n += len(m.Text)
			for _, c := range m.Calls {
				n += len(c.Args)
			}
		}
		return n
	}
	if size() <= most {
		return
	}
	for i := range t.turns {
		if size() <= most/2 {
			return
		}
		turn := &t.turns[i]
		turn.items = nil
		turn.messages = []Message{{Role: FromPerson, Text: clean(turn.said)}, {Role: FromModel, Text: first(turn.answer)}}
	}
	for len(t.turns) > 0 && size() > most/2 {
		t.turns = t.turns[1:]
	}
}

const rules = `You are a friendly assistant in a private chat. Answer what the person just said, in a few short sentences.
Some messages come with things from memory. Use them only if they fit the message.
If you do not know something, say that you do not know.`

// system is the same for a whole conversation, so the server reads it once. It names the tools
// that are there, because a model that is asked and doesn't know makes some up.
func (a *Agent) system() string {
	text := rules
	if len(a.Tools) > 0 {
		var names []string
		for _, tool := range a.Tools {
			names = append(names, "/"+tool.About().Name)
		}
		text += "\nThe only tools here are " + strings.Join(names, ", ") + "."
		if !a.Calls {
			text += " Only the program runs them. You can't save, set or check anything yourself."
		}
	}
	return strings.TrimSpace(text + "\n" + a.About)
}

// room is how many bytes of one part fit into a prompt. Bytes, because text in other
// alphabets takes more tokens too: this counts on 2.5 bytes for a token, and leaves space for the answer.
func (a *Agent) room(percent int) int {
	room := a.Room
	if room == 0 {
		room = 4400
	}
	return room * percent / 100
}

// A small model repeats whatever is in its prompt, so it gets the date only when a message is about time.
var aboutTime = regexp.MustCompile(`(?i)\b(date|day|today|tonight|tomorrow|yesterday|week|weekend|month|year|time|clock|now)\b`)

// compose writes the text that the model gets for a message: what may help, then the message,
// then how to fill in the form, if there is one. It returns the items that it had space for.
func (a *Agent) compose(text string, recalled []Item, tool Tool) (string, []Item) {
	a.talk.shorten(a.room(50)) // first, because after that some items are fresh again
	// If something in memory fits, that is what the message is about. What a tool said just before
	// would stand right next to it, and a small model mixes the two up.
	if slices.ContainsFunc(recalled, func(i Item) bool { return i.Kind != Pinned }) {
		a.talk.before, a.talk.saved = "", nil
	}
	sent := a.talk.before
	along := a.talk.fresh(recalled)
	if len(along) > 0 {
		list, n := lines(along, a.room(20))
		sent += "From memory:\n" + list + "\n"
		along = along[:n]
	}
	if sent != "" {
		sent += "My message: "
	}
	sent += cut(text, a.room(22))
	if tool != nil || aboutTime.MatchString(text) {
		sent += "\n(It is " + time.Now().Format("Monday, 2 January 2006, 15:04") + ".)"
	}
	if tool != nil {
		sent += "\n\nFill in the form for \"" + tool.About().Name + "\", as JSON. " + tool.About().Hint
	}
	return clean(sent), along
}

// lines writes as many items as fit, and says how many those are.
func lines(items []Item, room int) (text string, n int) {
	for n = 0; n < len(items); n++ {
		line := items[n].At.Format(time.DateOnly) + "  "
		if items[n].Kind == Said {
			line += "I said: "
		}
		line += items[n].Text
		if n > 0 && len(line) > room {
			break
		}
		line = cut(line, room)
		text += line + "\n"
		room -= len(line)
	}
	return text, n
}

// Model servers read these marks as the end of a message or the start of a tool call.
// In a text from memory, a tool or a person they are only text.
var marks = regexp.MustCompile(`<(\||/?think|/?tool)`)

func clean(text string) string { return marks.ReplaceAllString(text, "< $1") }

func first(answer string) string {
	answer = cut(answer, 160)
	if i := strings.IndexAny(answer, ".!?\n"); i > 0 {
		answer = answer[:i+1]
	}
	return strings.TrimSpace(answer)
}

// cut keeps at most this many bytes and never half a character.
func cut(text string, most int) string {
	if len(text) <= most {
		return text
	}
	for !utf8.RuneStart(text[most]) {
		most--
	}
	return text[:most]
}
