// Package telegram is a way in from your phone: a Telegram bot that answers one person.
// It asks Telegram for new messages itself, so nothing has to be opened to the internet.
package telegram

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

const help = `Send me anything and I save it.
End it with a question mark and I answer from what you saved.

/find lamp - list the notes with a word
/pin TEXT - save a note that goes along with every question
/delete 12 - delete a note
/save TEXT - save it, even with a question mark
/ask TEXT - ask, even without one`

type Bot struct {
	Client Client
	Core   core.Core
	Owner  int64 // the only account that gets an answer
}

// Run answers messages one by one until ctx ends. An update counts as done only after
// it was handled and answered. Until then Telegram keeps it, for up to 24 hours.
func (b Bot) Run(ctx context.Context) {
	log.Print("telegram: waiting for messages")
	var done, told int64
	for ctx.Err() == nil {
		updates, err := b.Client.next(ctx, done)
		if err != nil {
			if ctx.Err() == nil { // a wrong token, or a second program with the same one
				log.Print(err)
				sleep(ctx, 30*second)
			}
			continue
		}
		// Telegram has forgotten what was done. Start from its oldest again, because
		// after a quiet week the numbers start anywhere, also below the last one.
		done = 0
		for _, u := range updates {
			err := b.handle(ctx, u)
			if err == nil {
				done = u.ID + 1
				continue
			}
			if ctx.Err() == nil {
				log.Print("telegram: a message has to wait: ", err)
				if told != u.ID {
					told = u.ID
					b.say(ctx, "I can't reach the notes right now. I'll keep trying, so don't send it again.")
				}
				sleep(ctx, 10*second)
			}
			break
		}
	}
}

// handle returns an error only if the update has to be handled again.
func (b Bot) handle(ctx context.Context, u update) error {
	m := u.Message
	if m == nil {
		m = u.Edited
	}
	// Silence for strangers, and for groups even when the owner writes there.
	if m == nil || m.From.ID != b.Owner || m.Chat.ID != b.Owner {
		return nil
	}
	if u.Edited != nil {
		return b.say(ctx, "I don't follow edits. Send it again as a new message.")
	}
	reply, err := b.reply(ctx, u.ID, m)
	if err != nil {
		return err
	}
	return b.say(ctx, reply)
}

func (b Bot) reply(ctx context.Context, id int64, m *message) (string, error) {
	command, text := parse(m.Text)
	switch command {
	case "/start", "/help":
		return help, nil
	case "/save", "/pin":
		saved, err := b.Core.SaveNote(ctx, core.Note{
			Text: text, Pinned: command == "/pin", At: time.Unix(m.Date, 0),
			Key: fmt.Sprintf("telegram:%s:%d:%d", b.Client.bot, id, m.Date),
		})
		if errors.Is(err, core.ErrEmpty) || errors.Is(err, core.ErrTooLong) {
			return "Not saved: " + err.Error() + ".", nil
		}
		return fmt.Sprintf("Saved as %d. Undo: /delete_%d", saved, saved), err
	case "/ask":
		if text == "" {
			return "Put the question after it, like this: /ask where is the lamp", nil
		}
		return b.ask(ctx, text)
	case "/find":
		if text == "" {
			return "Put a word after it, like this: /find lamp", nil
		}
		notes, err := b.Core.Find(ctx, text)
		if len(notes) == 0 {
			return core.NothingSaved, err
		}
		return list(notes), err
	case "/delete":
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return "Put the number of the note after it, like this: /delete 12", nil
		}
		if err := b.Core.Delete(ctx, id); errors.Is(err, core.ErrNotFound) {
			return fmt.Sprintf("There is no note %d.", id), nil
		} else if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %d.", id), nil
	case "":
		return "I can only read plain text, so nothing was saved.", nil
	default:
		return "Nothing saved, because I don't know " + command + ". To save it as it is, put /save in front.\n\n" + help, nil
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

// ask shows that something is happening while a slow model works.
func (b Bot) ask(ctx context.Context, question string) (string, error) {
	var answer core.Answer
	var err error
	done := make(chan struct{})
	go func() {
		answer, err = b.Core.Ask(ctx, question)
		close(done)
	}()
	slow := time.After(2 * second)
	typing := time.NewTicker(4 * second) // Telegram shows it for 5 seconds
	defer typing.Stop()
	for waiting := true; waiting; {
		select {
		case <-done:
			waiting = false
		case <-slow:
			b.say(ctx, "Reading your notes. This can take a minute or two.")
			b.typing(ctx)
		case <-typing.C:
			b.typing(ctx)
		}
	}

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
	// Show the notes that the answer names, so that you can check it. If it names none, show all it got.
	var named []core.Note
	for _, n := range answer.Notes {
		if strings.Contains(answer.Text, fmt.Sprintf("[%d]", n.ID)) {
			named = append(named, n)
		}
	}
	if named == nil {
		return answer.Text + "\n\nIt was given these notes:\n" + list(answer.Notes), nil
	}
	return answer.Text + "\n\nFrom:\n" + list(named), nil
}

func (b Bot) typing(ctx context.Context) {
	b.Client.once(ctx, 3*time.Second, "sendChatAction", map[string]any{"chat_id": b.Owner, "action": "typing"}, nil)
}

// say returns an error only if ctx ended. If Telegram refuses a text for good, trying again will not help.
func (b Bot) say(ctx context.Context, text string) error {
	if err := b.Client.send(ctx, b.Owner, text); err != nil && ctx.Err() == nil {
		log.Print(err)
	}
	return ctx.Err()
}

func list(notes []core.Note) string {
	var lines []string
	for _, n := range notes {
		lines = append(lines, fmt.Sprintf("[%d] %s  %s", n.ID, n.At.Format(time.DateOnly), n.Text))
	}
	return strings.Join(lines, "\n")
}
