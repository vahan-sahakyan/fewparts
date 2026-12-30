// Package chat decides what a text message means and what to answer. It knows no messenger.
// A messenger receives texts, checks who wrote them, calls Reply and sends what comes back.
package chat

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vahan-sahakyan/fewparts/core"
)

const Help = `Send me anything and I save it.
End it with a question mark and I answer from what you saved.

/find lamp - list the notes with a word
/pin TEXT - save a note that goes along with every question
/delete 12 - delete a note
/save TEXT - save it, even with a question mark
/ask TEXT - ask, even without one`

type Message struct {
	Text string
	At   time.Time
	Key  string // the same when the messenger delivers a message again, so that it is saved once
}

type Chat struct {
	Core core.Core
	// Busy shows that a question is being worked on, until its ctx ends. The reply waits
	// for Busy to return, so nothing it sends can come after the answer. It may be nil.
	Busy func(ctx context.Context)
}

// Reply returns an error only if the message has to be handled again.
func (c Chat) Reply(ctx context.Context, m Message) (string, error) {
	command, text := parse(m.Text)
	switch command {
	case "/start", "/help":
		return Help, nil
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
		return "Nothing saved, because I don't know " + command + ". To save it as it is, put /save in front.\n\n" + Help, nil
	}
}

// parse decides what a message is. Without a command, a question mark makes it a question,
// and everything else is a note. The Armenian mark sits inside a word, not at the end.
func parse(text string) (command, rest string) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return "", ""
	case !strings.HasPrefix(text, "/"):
		if strings.HasSuffix(text, "?") || strings.Contains(text, "՞") {
			return "/ask", text
		}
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

func (c Chat) ask(ctx context.Context, question string) (string, error) {
	working, stop := context.WithCancel(ctx)
	defer stop()
	quiet := make(chan struct{})
	go func() {
		defer close(quiet)
		if c.Busy != nil {
			c.Busy(working)
		}
	}()
	answer, err := c.Core.Ask(ctx, question)
	stop()
	<-quiet

	switch {
	case err != nil:
		return "", err
	case answer.ModelErr != nil:
		if !errors.Is(answer.ModelErr, core.ErrNoModel) {
			log.Print("model: ", answer.ModelErr)
		}
		return "No answer from the model, but these notes match:\n\n" + list(answer.Notes), nil
	case len(answer.Notes) == 0:
		return answer.Text, nil
	}
	return answer.Text + "\n\nNotes that match:\n" + list(answer.Notes), nil
}

func list(notes []core.Note) string {
	var lines []string
	for _, n := range notes {
		lines = append(lines, fmt.Sprintf("[%d] %s  %s", n.ID, n.At.Format(time.DateOnly), n.Text))
	}
	return strings.Join(lines, "\n")
}
