// Package chat decides what a text message means and what to answer. It knows no messenger.
// A messenger receives texts, checks who wrote them, calls Reply and sends what comes back.
package chat

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

const commands = `

/find lamp - list the notes with a word
/save TEXT - save a note
/pin TEXT - save a note that goes along with every message
/delete 12 - delete a note
/ask TEXT - answer from the notes alone`

const help = `Write to me as you would to anyone. I remember the last few messages, and I use your notes when they fit.
Start with "remember" and I save it, like: remember the lamp is on the top shelf.` + commands + `
/new - forget what we talked about, but not the notes`

const helpNoModel = `Send me anything and I save it.
End it with a question mark and I look it up in what you saved.` + commands

type Message struct {
	Text string
	At   time.Time
	Key  string // the same when the messenger delivers a message again, so that it is saved once
}

// Chat is one conversation. It answers one message at a time.
type Chat struct {
	Core core.Core
	// Busy shows that a question is being worked on, until its ctx ends. The reply waits
	// for Busy to return, so nothing it sends can come after the answer. It may be nil.
	Busy func(ctx context.Context)

	said []string // the last messages, theirs and ours in turn; a restart forgets them
}

// maxSaid is how much of the conversation the model gets, in bytes. See core for why it is little.
const maxSaid = 1800

// Reply returns an error only if the message has to be handled again.
func (c *Chat) Reply(ctx context.Context, m Message) (string, error) {
	command, text := parse(m.Text, c.Core.Model != nil)
	switch command {
	case "/start", "/help":
		return c.help(), nil
	case "/chat":
		return c.chat(ctx, text)
	case "/remind":
		return "I can't set reminders or alarms. I can save it as a note: start with \"remember\".", nil
	case "/new":
		c.said = nil
		return "Forgotten. Your notes are still here.", nil
	case "/save", "/pin":
		saved, err := c.Core.SaveNote(ctx, core.Note{Text: text, Pinned: command == "/pin", At: m.At, Key: m.Key})
		if errors.Is(err, core.ErrEmpty) || errors.Is(err, core.ErrTooLong) {
			return "Not saved: " + err.Error() + ".", nil
		}
		return fmt.Sprintf("Saved as %d. Undo: /delete_%d", saved, saved), err
	case "/ask":
		if text == "" {
			return "Put the question after it, like this: /ask where is the lamp", nil
		}
		return c.ask(ctx, text)
	case "/find":
		if text == "" {
			return "Put a word after it, like this: /find lamp", nil
		}
		notes, err := c.Core.Find(ctx, text)
		if len(notes) == 0 {
			return core.NothingSaved, err
		}
		return list(notes), err
	case "/delete":
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return "Put the number of the note after it, like this: /delete 12", nil
		}
		if err := c.Core.Delete(ctx, id); errors.Is(err, core.ErrNotFound) {
			return fmt.Sprintf("There is no note %d.", id), nil
		} else if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %d.", id), nil
	case "":
		return "I can only read plain text, so nothing was saved.", nil
	default:
		return "Nothing saved, because I don't know " + command + ". To save it as it is, put /save in front.\n\n" + c.help(), nil
	}
}

func (c *Chat) help() string {
	if c.Core.Model == nil {
		return helpNoModel
	}
	return help
}

// remember is how people ask to save something, in English, Armenian and Russian.
var remember = regexp.MustCompile(`(?is)^(?:please\s+)?(?:remember|հիշիր|запомни)(?:\s*[,:]\s*|\s+)(?:(?:that|to|որ|что)\s+)?(\S.*)$`)

// reminder is what a small model would promise and never do, so it does not get to answer.
var reminder = regexp.MustCompile(`(?i)^(?:(?:please|can you|could you|will you)\s+)*(?:remind me|wake me|set (?:me )?(?:a|an|the)?\s*(?:reminder|alarm|timer))\b`)

// parse decides what a message is. With a model, everything without a command is a conversation,
// except what starts with "remember". Without one, a question mark makes it a question, and
// everything else is a note. The Armenian mark sits inside a word, not at the end.
func parse(text string, model bool) (command, rest string) {
	text = strings.TrimSpace(text)
	question := strings.HasSuffix(text, "?") || strings.Contains(text, "՞")
	switch note := remember.FindStringSubmatch(text); {
	case text == "":
		return "", ""
	case note != nil && !question:
		first, size := utf8.DecodeRuneInString(note[1])
		return "/save", string(unicode.ToUpper(first)) + note[1][size:]
	case strings.HasPrefix(text, "/"):
	case model && reminder.MatchString(text):
		return "/remind", text
	case model:
		return "/chat", text
	case question:
		return "/ask", text
	default:
		return "/save", text
	}
	command = text
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		command, rest = text[:i], strings.TrimSpace(text[i:])
	}
	command = strings.ToLower(command)
	if id, ok := strings.CutPrefix(command, "/delete_"); ok && rest == "" { // one word, so that a tap sends it
		return "/delete", id
	}
	return command, rest
}

// busy runs work, and Busy next to it.
func (c *Chat) busy(ctx context.Context, work func() (core.Answer, error)) (core.Answer, error) {
	working, stop := context.WithCancel(ctx)
	defer stop()
	quiet := make(chan struct{})
	go func() {
		defer close(quiet)
		if c.Busy != nil {
			c.Busy(working)
		}
	}()
	answer, err := work()
	stop()
	<-quiet
	if answer.ModelErr != nil && !errors.Is(answer.ModelErr, core.ErrNoModel) {
		log.Print("model: ", answer.ModelErr)
	}
	return answer, err
}

func (c *Chat) ask(ctx context.Context, question string) (string, error) {
	answer, err := c.busy(ctx, func() (core.Answer, error) { return c.Core.Ask(ctx, question) })
	switch {
	case err != nil:
		return "", err
	case answer.ModelErr != nil:
		return "No answer from the model, but these notes match:\n\n" + list(answer.Notes), nil
	case len(answer.Notes) == 0:
		return answer.Text, nil
	}
	return answer.Text + "\n\nNotes that match:\n" + list(answer.Notes), nil
}

func (c *Chat) chat(ctx context.Context, text string) (string, error) {
	if text == "" {
		return c.help(), nil
	}
	answer, err := c.busy(ctx, func() (core.Answer, error) { return c.Core.Chat(ctx, c.said, text) })
	notes := ""
	if len(answer.Notes) > 0 {
		notes = "\n\nNotes that match:\n" + list(answer.Notes)
	}
	switch {
	case err != nil:
		return "", err
	case answer.ModelErr != nil:
		c.said = nil // in case the conversation is what the model choked on
		return "The model gave no answer. Try again in a minute." + notes, nil
	}
	c.said = append(c.said, text, answer.Text)
	size := 0
	for _, t := range c.said {
		size += len(t)
	}
	// Forget half at once, not a little each time: whenever the start changes, the model reads all of it again.
	for most := maxSaid; size > most && len(c.said) > 0; most = maxSaid / 2 {
		size -= len(c.said[0]) + len(c.said[1])
		c.said = c.said[2:]
	}
	// The notes stand below an answer to a question, so that it can be checked.
	if !strings.Contains(text, "?") && !strings.Contains(text, "՞") {
		notes = ""
	}
	return answer.Text + notes, nil
}

func list(notes []core.Note) string {
	var lines []string
	for _, n := range notes {
		lines = append(lines, fmt.Sprintf("[%d] %s  %s", n.ID, n.At.Format(time.DateOnly), n.Text))
	}
	return strings.Join(lines, "\n")
}
