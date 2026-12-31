// Package telegram is a way in from your phone: a Telegram bot that answers one person.
// It asks Telegram for new messages itself, so nothing has to be opened to the internet.
// What a message means is decided in package core.
package telegram

import (
	"context"
	"fmt"
	"log"
	"time"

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
					b.say(ctx, "I can't reach my memory right now. I'll keep trying, so don't send it again.")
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
	b.Agent.Kept = func(ctx context.Context) error { return b.Client.mark(ctx, m.Chat.ID, m.ID) }
	reply, err := b.Agent.Reply(ctx, core.Input{
		Text: m.Text, At: time.Unix(m.Date, 0),
		Key: fmt.Sprintf("telegram:%s:%d:%d", b.Client.bot, u.ID, m.Date),
	})
	if err != nil {
		return err
	}
	return b.say(ctx, reply)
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
	err := b.Client.send(ctx, b.Owner, text)
	if err == nil {
		b.Agent.Told(text)
	}
	return err
}

// say is for answers. It returns an error only if ctx ended: if Telegram refuses an answer,
// the message must not be handled again.
func (b Bot) say(ctx context.Context, text string) error {
	if err := b.Client.send(ctx, b.Owner, text); err != nil && ctx.Err() == nil {
		log.Print(err)
	}
	return ctx.Err()
}
