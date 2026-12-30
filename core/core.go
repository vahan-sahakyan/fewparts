// Package core holds the rules of the program.
// It does not know about SQLite, HTTP or any particular model.
package core

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxText is the longest note, in characters, that Save accepts.
const MaxText = 2000

// A small model has little room for text, and on a weak machine reading is nearly all of the wait.
// So the model gets only this many bytes of a question and of notes. Bytes, because text in
// other alphabets takes more of both.
const (
	maxQuestion = 600
	maxNotes    = 2500

	maxMessage   = 1000 // the same for Chat, which needs room for what was said before
	maxChatNotes = 1000

	maxTitled = 600 // of a note, when the model writes its title
	maxTitle  = 150
)

var (
	ErrEmpty    = errors.New("the text is empty")
	ErrTooLong  = fmt.Errorf("the text is longer than %d characters", MaxText)
	ErrNotFound = errors.New("no such note")
	ErrNoModel  = errors.New("no model is set up")
)

type Note struct {
	ID     int64     `json:"id"`
	Text   string    `json:"text"`
	Pinned bool      `json:"pinned"`
	At     time.Time `json:"at"`
	Key    string    `json:"-"` // optional, see SaveNote
}

// Memory is where notes live. Every implementation must pass coretest.Memory.
type Memory interface {
	Save(ctx context.Context, n Note) (int64, error) // same Key again: nothing new, the first id
	Search(ctx context.Context, question string, limit int) ([]Note, error)
	Pinned(ctx context.Context) ([]Note, error)
	Delete(ctx context.Context, id int64) error // ErrNotFound if it is not there

	// Search also finds a note by the words of its title. Untitled returns the notes that
	// SetTitle was never called for, oldest first. An empty title counts as one.
	Untitled(ctx context.Context, limit int) ([]Note, error)
	SetTitle(ctx context.Context, id int64, title string) error // ErrNotFound if it is not there
}

// Model turns a conversation into the next reply. Every implementation must pass coretest.Model.
type Model interface {
	// said is what the person and the model said in turn. The person is first and last.
	Complete(ctx context.Context, system string, said ...string) (string, error)
}

type Core struct {
	Memory Memory
	Model  Model  // nil means no model: Save and Find still work
	About  string // what the model should know about itself in a Chat; may be empty
}

func (c Core) Save(ctx context.Context, text string, pinned bool) (int64, error) {
	return c.SaveNote(ctx, Note{Text: text, Pinned: pinned, At: time.Now()})
}

// SaveNote is for callers that may repeat themselves after a crash or a lost connection.
// Give the note a Key that stays the same, and it is saved once however often you call.
func (c Core) SaveNote(ctx context.Context, n Note) (int64, error) {
	n.Text = strings.TrimSpace(n.Text)
	if n.Text == "" {
		return 0, ErrEmpty
	}
	if len([]rune(n.Text)) > MaxText {
		return 0, ErrTooLong
	}
	return c.Memory.Save(ctx, n)
}

func (c Core) Find(ctx context.Context, question string) ([]Note, error) {
	return c.Memory.Search(ctx, question, 20)
}

func (c Core) Delete(ctx context.Context, id int64) error {
	return c.Memory.Delete(ctx, id)
}

const titleSystem = `You write search words for a note, so that the person finds it later with other words.
Reply with one line: a short title, then five or six everyday words the person might use when they need the note.
Do not explain.`

// WriteTitles gives every note without a title one, so that Search finds it by more than its own words.
// It is slow with a small model, so run it on the side. After an error, call it again later.
func (c Core) WriteTitles(ctx context.Context) error {
	if c.Model == nil {
		return ErrNoModel
	}
	for {
		notes, err := c.Memory.Untitled(ctx, 1) // one at a time, because a note can be deleted meanwhile
		if err != nil || len(notes) == 0 {
			return err
		}
		reply, err := c.Model.Complete(ctx, titleSystem, "Note: "+cut(notes[0].Text, maxTitled))
		if err != nil {
			return err
		}
		if err := c.Memory.SetTitle(ctx, notes[0].ID, title(reply)); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
}

// title keeps the words worth searching for, each once: a small model likes to repeat itself.
func title(reply string) string {
	seen := map[string]bool{}
	var words []string
	for _, w := range Words(cut(reply, maxTitle)) {
		if !seen[w] && w != "title" && w != "note" && w != "search" && w != "words" {
			seen[w] = true
			words = append(words, w)
		}
	}
	return strings.Join(words, " ")
}

// Answer always carries the notes that match, also those the model had no room for.
// If the model failed, Text is empty, ModelErr says why, and Notes is still filled.
type Answer struct {
	Text     string
	Notes    []Note
	ModelErr error
}

const NothingSaved = "Nothing saved about that."

const system = `Answer the question using only the notes below it.
Keep it short.
If the notes do not answer the question, reply exactly: ` + NothingSaved

// Ask answers from the notes. With no matching note it does not call the model,
// so the model gets no chance to make something up.
func (c Core) Ask(ctx context.Context, question string) (Answer, error) {
	notes, err := c.Memory.Search(ctx, question, 5)
	if err != nil {
		return Answer{}, err
	}
	if len(notes) == 0 {
		return Answer{Text: NothingSaved}, nil
	}
	pinned, err := c.Memory.Pinned(ctx)
	if err != nil {
		return Answer{}, err
	}
	notes = merge(merge(notes[:1:1], pinned), notes[1:]) // the best match first, then what is always sent
	if c.Model == nil {
		return Answer{Notes: notes, ModelErr: ErrNoModel}, nil
	}

	text, err := c.Model.Complete(ctx, system, prompt(question, notes))
	return Answer{Text: text, Notes: notes, ModelErr: err}, nil
}

const chatSystem = `You are a friendly assistant in a private chat. Answer what the person just said, in a few short sentences.
Some messages come with notes that the person saved earlier. Use them only if they fit the message.
If you do not know something, say that you do not know.`

// A small model repeats whatever is in its instructions, so it gets the date only when a message is about time.
var aboutTime = regexp.MustCompile(`(?i)\b(date|day|today|tonight|tomorrow|yesterday|week|weekend|month|year|time|clock|now)\b`)

// Chat answers a message in a conversation, and adds the notes that match it.
// said is what was said before: the person, then the model, and so on. It ends with the model.
func (c Core) Chat(ctx context.Context, said []string, text string) (Answer, error) {
	notes, err := c.Memory.Search(ctx, text, 3)
	if err != nil {
		return Answer{}, err
	}
	pinned, err := c.Memory.Pinned(ctx)
	if err != nil {
		return Answer{}, err
	}
	if c.Model == nil {
		return Answer{Notes: notes, ModelErr: ErrNoModel}, nil
	}
	message := cut(text, maxMessage)
	if all := merge(notes, pinned); len(all) > 0 {
		message = "My notes:\n" + lines(all, maxChatNotes) + "\nMy message: " + message
	}
	if aboutTime.MatchString(text) {
		message += "\n(It is " + time.Now().Format("Monday, 2 January 2006, 15:04") + ".)"
	}
	// What was said before goes first and stays the same, so a server that remembers
	// the last prompt has to read only what is new.
	said = append(said[:len(said):len(said)], message)
	reply, err := c.Model.Complete(ctx, strings.TrimSpace(chatSystem+"\n"+c.About), said...)
	return Answer{Text: reply, Notes: notes, ModelErr: err}, nil
}

// prompt leaves the numbers of the notes out: a small model quotes wrong ones.
func prompt(question string, notes []Note) string {
	return "Question: " + cut(question, maxQuestion) + "\n\nNotes:\n" + lines(notes, maxNotes)
}

func lines(notes []Note, room int) string {
	text := ""
	for _, n := range notes {
		line := cut(n.At.Format(time.DateOnly)+"  "+n.Text, room)
		text += line + "\n"
		if room -= len(line); room < 100 { // too little for another note to make sense
			break
		}
	}
	return text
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

func merge(notes, more []Note) []Note {
	seen := map[int64]bool{}
	for _, n := range notes {
		seen[n.ID] = true
	}
	for _, n := range more {
		if !seen[n.ID] {
			notes = append(notes, n)
		}
	}
	return notes
}

// Words splits a question into the words worth searching for.
func Words(question string) []string {
	split := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(question), split) {
		if !small[w] {
			words = append(words, w)
		}
	}
	return words
}

// Words that appear in most English sentences. Without this list,
// "what is my ..." would match nearly every note.
var small = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or not of to in on at by for from with about
		i me my you your he she it its we our they their this that these those
		is am are was were be been do does did have has had can could will would should
		what when where which who whom whose why how s t m re ve ll d`) {
		small[w] = true
	}
}
