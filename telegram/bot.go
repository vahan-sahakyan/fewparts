// Package telegram is a way in from your phone: a Telegram bot that answers one person.
// It asks Telegram for new messages itself, so nothing has to be opened to the internet.
// What a message means is decided in package core.
package telegram

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

type Bot struct {
	Client Client
	Agent  *core.Agent
	Owner  int64 // the only account that gets an answer

	Draw func(core.Chart) ([]byte, error) // makes a picture of a chart, because Telegram draws none. If it is nil, charts come in words
}

// Run answers messages one by one until ctx ends. An update counts as done only after
// it was handled and answered. Until then Telegram keeps it, for up to 24 hours.
func (b Bot) Run(ctx context.Context) {
	log.Print("telegram: waiting for messages")
	var done, told int64
	var new opened
	now := recent{asked: map[int64]asked{}}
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
			err := b.handle(ctx, u, &new, &now)
			if err == nil {
				done = u.ID + 1
				continue
			}
			if ctx.Err() == nil {
				log.Print("telegram: a message has to wait: ", err)
				if told != u.ID {
					told = u.ID
					b.say(ctx, place{}, "I can't reach my memory right now. I'll keep trying, so don't send it again.")
				}
				sleep(ctx, 10*second)
			}
			break
		}
	}
}

// opened is a topic that the bot opened for a message, in case that one has to be handled again.
type opened struct{ update, topic int64 }

// recent is what the bot knows about its buttons. After a restart it knows nothing, and then the agent doesn't either.
type recent struct {
	asked           map[int64]asked // the last question with buttons in each topic
	pressed, update int64           // the last message with a press, and that press
}

type asked struct {
	question string
	in       message // where it stands
}

// handle returns an error only if the update has to be handled again.
func (b Bot) handle(ctx context.Context, u update, new *opened, now *recent) error {
	if u.Press != nil {
		return b.press(ctx, u, now)
	}
	m := u.Message
	if m == nil {
		m = u.Edited
	}
	// Silence for strangers, and for groups even when the owner writes there.
	if m == nil || m.From.ID != b.Owner || m.Chat.ID != b.Owner || m.aboutTopic() {
		return nil
	}
	to := place{topic: m.topic()}
	if u.Edited != nil {
		return b.say(ctx, to, "I don't follow edits. Send it again as a new message.")
	}
	var bot account
	if to.topic == 0 && m.Text != "" && m.Text[0] != '/' { // a command is no conversation
		if new.update != u.ID {
			*new = opened{update: u.ID}
		}
		if bot = b.Client.me(ctx); bot.Topics && new.topic == 0 {
			new.topic = b.Client.open(ctx, b.Owner, m.Text)
		}
		if new.topic != 0 {
			to = place{topic: new.topic, answers: m.ID}
		}
	}
	b.Agent.Kept = func(ctx context.Context) error { return b.Client.mark(ctx, m.Chat.ID, m.ID) }
	b.Agent.Busy = func(ctx context.Context) { b.busy(ctx, to) }
	err := b.answer(ctx, to, core.Input{
		Text: m.Text, Sites: m.sites(), At: time.Unix(m.Date, 0), Talk: talk(to.topic),
		Key: fmt.Sprintf("telegram:%s:%d:%d", b.Client.bot, u.ID, m.Date),
	}, now)
	if err != nil || to.answers == 0 {
		return err
	}
	return b.say(ctx, place{}, fmt.Sprintf("I answered in a topic of its own: https://t.me/%s/%d", bot.Username, to.topic))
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
	to := place{topic: m.topic()}
	if now.asked[to.topic].in.ID == m.ID {
		delete(now.asked, to.topic)
	}
	b.Client.taken(ctx, p, "")
	b.Client.close(ctx, b.Owner, *m, "You chose: "+m.Keys.label(p.Data, text))
	b.Agent.Kept = nil // a mark belongs to a message of the person, and this is none
	b.Agent.Busy = func(ctx context.Context) { b.busy(ctx, to) }
	return b.answer(ctx, to, core.Input{
		Text: text, To: question, At: time.Now(), Talk: talk(to.topic),
		Key: fmt.Sprintf("telegram:%s:%d:press", b.Client.bot, u.ID),
	}, now)
}

// answer lets the agent answer, and puts its choices on buttons.
func (b Bot) answer(ctx context.Context, to place, in core.Input, now *recent) error {
	answer, err := b.Agent.Answer(ctx, in)
	if err != nil {
		return err
	}
	if was, ok := now.asked[to.topic]; ok && !b.Agent.Open(was.question) { // they typed the answer, or started afresh
		b.Client.close(ctx, b.Owner, was.in, "")
		delete(now.asked, to.topic)
	}
	rows := rows(answer.Choices)
	text, marks := format(answer.Parts(rows != nil))
	if rows == nil && marks == nil {
		if text != "" || len(answer.Charts) == 0 {
			b.say(ctx, to, text)
		}
		return b.charts(ctx, to, answer.Charts)
	}
	sent, err := b.Client.show(ctx, b.Owner, to, text, marks, rows)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Print("telegram: without buttons and marks: ", err)
		return b.say(ctx, to, answer.Text)
	}
	if rows != nil && answer.Choices[0].To != "" {
		now.asked[to.topic] = asked{answer.Choices[0].To, sent}
	}
	return b.charts(ctx, to, answer.Charts)
}

// charts come below the words that are about them. What can't be a picture comes in words.
func (b Bot) charts(ctx context.Context, to place, all []core.Chart) error {
	for _, c := range all {
		if b.Draw == nil {
			b.say(ctx, to, c.Words())
			continue
		}
		picture, err := b.Draw(c)
		if err == nil {
			sleep(ctx, second)
			if err = b.Client.photo(ctx, b.Owner, to, picture); to.topic != 0 && notThere(err) {
				err = b.Client.photo(ctx, b.Owner, place{}, picture)
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Print("a chart comes in words: ", err)
			b.say(ctx, to, c.Words())
		}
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

// Every topic is a conversation. The chat outside of them is one too, and the only one if there are no topics.
const outside = "telegram"

func talk(topic int64) string {
	if topic == 0 {
		return outside
	}
	return fmt.Sprintf("%s/%d", outside, topic)
}

// topic is 0 for a conversation that is in no topic, or came in another way.
func topic(talk string) int64 {
	number, _ := strings.CutPrefix(talk, outside+"/")
	n, _ := strconv.ParseInt(number, 10, 64)
	return n
}

// busy shows "typing" until the answer is there, and says something if that takes long.
func (b Bot) busy(ctx context.Context, to place) {
	slow := time.After(30 * second)
	b.Client.typing(ctx, b.Owner, to)
	typing := time.NewTicker(4 * second) // Telegram shows it for 5 seconds
	defer typing.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slow:
			b.say(ctx, place{topic: to.topic}, "Still working on it.")
			b.Client.typing(ctx, b.Owner, to)
		case <-typing.C:
			b.Client.typing(ctx, b.Owner, to)
		}
	}
}

// Say is a remind.Say. A text that belongs to no topic, or to one that is gone, gets a new one, so that an answer
// to it has a place. Without an error, Telegram has taken it, and it belongs to the conversation.
func (b Bot) Say(ctx context.Context, conversation, text string) (string, error) {
	to, err := place{topic: topic(conversation)}, error(nil)
	if to.topic != 0 {
		_, err = b.Client.send(ctx, b.Owner, to, text)
	}
	if to.topic == 0 || notThere(err) {
		if to.topic = 0; b.Client.me(ctx).Topics {
			to.topic = b.Client.open(ctx, b.Owner, text)
		}
		_, err = b.Client.send(ctx, b.Owner, to, text)
	}
	if err != nil {
		return "", err
	}
	b.Agent.Told(talk(to.topic), text)
	return talk(to.topic), nil
}

// say is for answers. It returns an error only if ctx ended: if Telegram refuses an answer,
// the message must not be handled again.
func (b Bot) say(ctx context.Context, to place, text string) error {
	_, err := b.Client.send(ctx, b.Owner, to, text)
	if to.topic != 0 && notThere(err) {
		_, err = b.Client.send(ctx, b.Owner, place{}, text) // the person took the topic away meanwhile
	}
	if err != nil && ctx.Err() == nil {
		log.Print(err)
	}
	return ctx.Err()
}
