// Package telegram is a way in from your phone: a Telegram bot that answers one person.
// It asks Telegram for new messages itself, so nothing has to be opened to the internet.
// What a message means is decided in package core.
package telegram

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

type Bot struct {
	Client Client
	Agent  *core.Agent
	Owner  int64 // the only account that gets an answer
}

// Run answers messages one by one until ctx ends. An update counts as done only after
// it was handled and answered. Until then Telegram keeps it, for up to 24 hours.
func (b Bot) Run(ctx context.Context) {
	b.Agent.Busy = b.busy
	log.Print("telegram: waiting for messages")
	var done, told int64
	var now recent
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
			err := b.handle(ctx, u, &now)
			if err == nil {
				done = u.ID + 1
				continue
			}
			if ctx.Err() == nil {
				log.Print("telegram: a message has to wait: ", err)
				if told != u.ID {
					told = u.ID
					b.say(ctx, "I can't reach my memory right now. I'll keep trying, so don't send it again.")
				}
				sleep(ctx, 10*second)
			}
			break
		}
	}
}

// recent is what the bot knows about its buttons. After a restart it knows nothing, and then the agent doesn't either.
type recent struct {
	question        string  // the last one with buttons
	asked           message // where it stands
	pressed, update int64   // the last message with a press, and that press
}

// handle returns an error only if the update has to be handled again.
func (b Bot) handle(ctx context.Context, u update, now *recent) error {
	if u.Press != nil {
		return b.press(ctx, u, now)
	}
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
	b.Agent.Kept = func(ctx context.Context) error { return b.Client.mark(ctx, m.Chat.ID, m.ID) }
	return b.answer(ctx, core.Input{
		Text: m.Text, At: time.Unix(m.Date, 0),
		Key: fmt.Sprintf("telegram:%s:%d:%d", b.Client.bot, u.ID, m.Date),
	}, now)
}

const closed = "This question is closed, so the button did nothing. Write again what you want."

// press takes a button for what stands on it. It counts once, and only for the question above it.
func (b Bot) press(ctx context.Context, u update, now *recent) error {
	p, m := u.Press, u.Press.Message
	if p.From.ID != b.Owner || m == nil || m.Chat.ID != b.Owner {
		return nil
	}
	if now.pressed == m.ID && now.update != u.ID { // a second finger, before the buttons were gone
		b.Client.taken(ctx, p, "")
		return ctx.Err()
	}
	question, text, _ := strings.Cut(p.Data, ":")
	if question != "" && !b.Agent.Open(question) {
		b.Client.taken(ctx, p, closed)
		b.Client.close(ctx, b.Owner, *m, closed)
		return ctx.Err()
	}
	now.pressed, now.update = m.ID, u.ID
	if now.asked.ID == m.ID {
		now.question = ""
	}
	b.Client.taken(ctx, p, "")
	b.Client.close(ctx, b.Owner, *m, "You chose: "+m.Keys.label(p.Data, text))
	b.Agent.Kept = nil // a mark belongs to a message of the person, and this is none
	return b.answer(ctx, core.Input{
		Text: text, To: question, At: time.Now(),
		Key: fmt.Sprintf("telegram:%s:%d:press", b.Client.bot, u.ID),
	}, now)
}

// answer lets the agent answer, and puts its choices on buttons.
func (b Bot) answer(ctx context.Context, in core.Input, now *recent) error {
	answer, err := b.Agent.Answer(ctx, in)
	if err != nil {
		return err
	}
	if now.question != "" && !b.Agent.Open(now.question) { // they typed the answer, or started afresh
		b.Client.close(ctx, b.Owner, now.asked, "")
		now.question = ""
	}
	rows := rows(answer.Choices)
	if rows == nil {
		return b.say(ctx, answer.Text)
	}
	sent, err := b.Client.send(ctx, b.Owner, answer.Short(), rows...)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Print("telegram: no buttons: ", err)
		return b.say(ctx, answer.Text)
	}
	if to := answer.Choices[0].To; to != "" {
		now.question, now.asked = to, sent
	}
	return ctx.Err()
}

// rows puts short choices next to each other, and a long one alone. It is nil if a choice doesn't fit on a button.
func rows(choices []core.Choice) (rows [][]button) {
	wide := true // the last row takes no other button
	for _, c := range choices {
		b := button{Label: c.Label, Data: c.To + ":" + c.Text}
		if len(b.Data) > 64 {
			return nil
		}
		long := utf8.RuneCountInString(c.Label) > 12
		if long || wide {
			rows = append(rows, nil)
		}
		rows[len(rows)-1] = append(rows[len(rows)-1], b)
		wide = long
	}
	return rows
}

// label is what stood on the button with this data.
func (k keyboard) label(data, otherwise string) string {
	for _, b := range slices.Concat(k.Rows...) {
		if b.Data == data {
			return b.Label
		}
	}
	return otherwise
}

// busy shows "typing" until the answer is there, and says something if that takes long.
func (b Bot) busy(ctx context.Context) {
	slow := time.After(30 * second)
	b.typing(ctx)
	typing := time.NewTicker(4 * second) // Telegram shows it for 5 seconds
	defer typing.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slow:
			b.say(ctx, "Still working on it.")
			b.typing(ctx)
		case <-typing.C:
			b.typing(ctx)
		}
	}
}

func (b Bot) typing(ctx context.Context) {
	b.Client.once(ctx, 3*time.Second, "sendChatAction", map[string]any{"chat_id": b.Owner, "action": "typing"}, nil)
}

// Say sends a message that is not an answer, such as a reminder. Without an error, Telegram has taken it,
// and it belongs to the conversation.
func (b Bot) Say(ctx context.Context, text string) error {
	_, err := b.Client.send(ctx, b.Owner, text)
	if err == nil {
		b.Agent.Told(text)
	}
	return err
}

// say is for answers. It returns an error only if ctx ended: if Telegram refuses an answer,
// the message must not be handled again.
func (b Bot) say(ctx context.Context, text string) error {
	if _, err := b.Client.send(ctx, b.Owner, text); err != nil && ctx.Err() == nil {
		log.Print(err)
	}
	return ctx.Err()
}
