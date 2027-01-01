// Package slack is a way in from Slack: an app that answers one person. Every message in a channel begins a conversation,
// which goes on in its thread. The program opens the connection itself, so nothing has to be opened to the internet.
// What a message means is decided in package core.
package slack

import (
	"cmp"
	"context"
	"encoding/json"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

type Bot struct {
	Client Client
	Agent  *core.Agent
	Owner  string // the only user that gets an answer
}

// place is a thread in a channel, and that is a conversation. Its name is the first message in it.
type place struct{ channel, thread string }

const outside = "slack"

// Here says whether a conversation is from here.
func Here(talk string) bool { return strings.HasPrefix(talk, outside+"/") }

func (p place) talk() string { return outside + "/" + p.channel + "/" + p.thread }

// where is empty for a conversation that came in another way.
func where(talk string) (p place) {
	if parts := strings.Split(talk, "/"); len(parts) == 3 && parts[0] == outside {
		p = place{parts[1], parts[2]}
	}
	return p
}

// job is a message or a press of the owner that waits for its turn.
type job struct {
	key     string // the same when Slack sends it again
	to      place
	id      string // the message itself
	alone   bool   // nobody else can be where it was written
	text    string
	sites   []string // see core.Input
	at      time.Time
	edited  bool
	press   *action
	pressed []json.RawMessage // the blocks of the message with the button
}

// state is what the bot knows while it runs. After a restart it knows nothing, and then the agent has no questions either.
type state struct {
	me    string           // the bot's own user
	asked map[string]asked // the last question with buttons in each conversation
}

type asked struct {
	question, id string
	blocks       []any // of the message with it
}

const maxWaiting = 100 // jobs. What comes on top of that, Slack keeps and sends again

// Run answers messages one by one until ctx ends. Slack hears at once that one has arrived, because it waits for
// three seconds and no model is that quick.
func (b Bot) Run(ctx context.Context) {
	now := state{asked: map[string]asked{}}
	for ctx.Err() == nil {
		var err error
		if now.me, err = b.Client.me(ctx); err == nil {
			break
		}
		if ctx.Err() == nil {
			log.Print(err)
			sleep(ctx, 60*second)
		}
	}
	log.Print("slack: waiting for messages")
	jobs := make(chan job, maxWaiting)
	go func() {
		defer close(jobs)
		var seen []string
		b.Client.listen(ctx, func(e envelope) bool {
			j, ok := read(e, b.Owner)
			if !ok || slices.Contains(seen, j.key) {
				return true
			}
			select {
			case jobs <- j:
				seen = append(seen[max(0, len(seen)-1000):], j.key)
				return true
			default:
				return false
			}
		})
	}()
	for j := range jobs {
		for told := false; ctx.Err() == nil; told = true {
			err := b.handle(ctx, j, now)
			if err == nil || ctx.Err() != nil {
				break
			}
			log.Print("slack: a message has to wait: ", err)
			if !told {
				b.say(ctx, j.to, "I can't reach my memory right now. I'll keep trying, so don't send it again.")
			}
			sleep(ctx, 10*second)
		}
	}
}

type message struct {
	Type     string   `json:"type"`
	Subtype  string   `json:"subtype"`
	Channel  string   `json:"channel"`
	Kind     string   `json:"channel_type"`
	User     string   `json:"user"`
	Bot      string   `json:"bot_id"`
	Text     string   `json:"text"`
	ID       string   `json:"ts"`
	Thread   string   `json:"thread_ts"`
	Event    string   `json:"event_ts"`
	Now      *message `json:"message"` // after an edit
	Previous *message `json:"previous_message"`
}

func (m message) place(channel string) place {
	if m.Thread != "" {
		return place{channel, m.Thread}
	}
	return place{channel, m.ID}
}

type action struct {
	ID    string `json:"action_id"`
	Value string `json:"value"`
	Label struct {
		Text string `json:"text"`
	} `json:"text"`
}

// read takes what the owner wrote or pressed, and nothing else: no strangers, no bots, and no public channel.
func read(e envelope, owner string) (j job, ok bool) {
	switch e.Type {
	case "events_api":
		var in struct{ Event message }
		if json.Unmarshal(e.Payload, &in) != nil {
			return j, false
		}
		m := in.Event
		if m.Type != "message" || m.Kind != "im" && m.Kind != "group" {
			return j, false
		}
		j = job{key: m.Channel + ":" + cmp.Or(m.Event, m.ID), alone: m.Kind == "im"}
		switch channel := m.Channel; m.Subtype {
		case "", "file_share", "thread_broadcast":
		case "message_changed": // also when Slack adds a preview
			if m.Now == nil || m.Previous == nil || m.Now.Text == m.Previous.Text {
				return j, false
			}
			m, j.edited = *m.Now, true
			m.Channel = channel
		default:
			return j, false
		}
		if m.User != owner || m.Bot != "" || m.ID == "" {
			return j, false
		}
		j.to, j.id, j.at = m.place(m.Channel), m.ID, when(m.ID)
		j.text, j.sites = decode(m.Text)
		return j, true
	case "interactive":
		var in struct {
			Type    string
			User    struct{ ID string }
			Channel struct{ ID string }
			Message struct {
				message
				Blocks []json.RawMessage
			}
			Actions []action
		}
		if json.Unmarshal(e.Payload, &in) != nil || in.Type != "block_actions" || in.User.ID != owner || in.Channel.ID == "" || in.Message.ID == "" || len(in.Actions) != 1 {
			return j, false
		}
		// One message, one press: a second finger, before the buttons were gone, has the same key.
		return job{key: "press:" + in.Channel.ID + ":" + in.Message.ID, to: in.Message.place(in.Channel.ID), id: in.Message.ID,
			alone: strings.HasPrefix(in.Channel.ID, "D"), at: time.Now(), press: &in.Actions[0], pressed: in.Message.Blocks}, true
	}
	return j, false
}

// direct returns a message that a person wrote to the bot alone.
func direct(e envelope) (message, bool) {
	var in struct{ Event message }
	err := json.Unmarshal(e.Payload, &in)
	m := in.Event
	return m, err == nil && e.Type == "events_api" && m.Type == "message" && m.Kind == "im" && m.Subtype == "" && m.User != "" && m.Bot == ""
}

func when(id string) time.Time {
	seconds, _, _ := strings.Cut(id, ".")
	n, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil {
		return time.Now()
	}
	return time.Unix(n, 0)
}

var marked = regexp.MustCompile(`<([^<>|]*)(?:\|([^<>]*))?>`)

// decode gives back what the person typed. Slack puts links between < and >, and writes three characters in another way.
// sites are the links that were typed without https://.
func decode(text string) (_ string, sites []string) {
	plain := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
	text = marked.ReplaceAllStringFunc(text, func(found string) string {
		parts := marked.FindStringSubmatch(found)
		to, label := parts[1], parts[2]
		switch {
		case label == "":
			return to
		case strings.HasPrefix(to, "@") || strings.HasPrefix(to, "#") || strings.HasPrefix(to, "!"):
			return to[:1] + strings.TrimPrefix(label, to[:1])
		case strings.HasSuffix(strings.TrimSuffix(to, "/"), strings.TrimSuffix(label, "/")): // it was typed without https://
			if strings.HasPrefix(to, "http") && !strings.Contains(label, "://") {
				sites = append(sites, plain.Replace(label))
			}
			return label
		}
		return label + " (" + to + ")"
	})
	return plain.Replace(text), sites
}

const (
	closed = "This question is closed, so the button did nothing. Write again what you want."
	crowd  = "Somebody else can read this channel, so I don't answer here. Write to me directly, or in a private channel where we are alone."
)

// handle returns an error only if the job has to be done again.
func (b Bot) handle(ctx context.Context, j job, now state) error {
	if !j.alone && !b.alone(ctx, j.to.channel, now.me) {
		return b.say(ctx, j.to, crowd)
	}
	if j.edited {
		return b.say(ctx, j.to, "I don't follow edits. Send it again as a new message.")
	}
	in := core.Input{Text: slashed(strings.TrimSpace(strings.TrimPrefix(j.text, "@"+now.me)), b.Agent), Sites: j.sites, At: j.at, Talk: j.to.talk(), Key: outside + ":" + j.key}
	b.Agent.Kept = func(ctx context.Context) error { return b.Client.react(ctx, "add", "writing_hand", j.to.channel, j.id) }
	if p := j.press; p != nil {
		question, text, _ := strings.Cut(p.Value, ":")
		keep := without(j.pressed)
		if question != "" && !b.Agent.Open(question) {
			b.close(ctx, j.to.channel, j.id, keep, closed)
			return ctx.Err()
		}
		if now.asked[in.Talk].id == j.id {
			delete(now.asked, in.Talk)
		}
		b.close(ctx, j.to.channel, j.id, keep, "You chose: "+p.Label.Text)
		in.Text, in.To, in.Sites = text, question, nil
		b.Agent.Kept = nil // a mark belongs to a message of the person, and this is none
	}
	busy := false
	b.Agent.Busy = func(ctx context.Context) {
		if !busy {
			busy = true
			b.Client.react(context.WithoutCancel(ctx), "add", "hourglass_flowing_sand", j.to.channel, j.id)
		}
	}
	defer func() {
		if busy {
			b.Client.react(context.WithoutCancel(ctx), "remove", "hourglass_flowing_sand", j.to.channel, j.id)
		}
	}()
	answer, err := b.Agent.Answer(ctx, in)
	if err != nil {
		return err
	}
	if was, ok := now.asked[in.Talk]; ok && !b.Agent.Open(was.question) { // they typed the answer, or started afresh
		b.close(ctx, j.to.channel, was.id, was.blocks, "")
		delete(now.asked, in.Talk)
	}
	buttons := actions(answer.Choices)
	parts := answer.Parts(buttons != nil)
	for i, p := range parts {
		if p.Kind != core.Printed { // that one is as it was printed
			parts[i].Text = typable(p.Text, b.Agent)
		}
	}
	id, blocks, err := b.show(ctx, j.to, parts, buttons)
	if refused(err) {
		log.Print(err, ", so it goes without buttons and blocks")
		return b.say(ctx, j.to, typable(answer.Text, b.Agent))
	}
	if err == nil && buttons != nil && answer.Choices[0].To != "" {
		now.asked[in.Talk] = asked{answer.Choices[0].To, id, blocks}
	}
	return b.charts(ctx, j.to, answer.Charts)
}

// alone says whether only the owner and the bot are in a channel. What a command prints is for no one else.
func (b Bot) alone(ctx context.Context, channel, me string) bool {
	all, err := b.Client.members(ctx, channel)
	if err != nil {
		if ctx.Err() == nil {
			log.Print(err)
		}
		return false
	}
	return slices.Contains(all, b.Owner) && !slices.ContainsFunc(all, func(who string) bool { return who != b.Owner && who != me })
}

// show sends an answer, and returns the last message of it with its blocks but for the buttons.
func (b Bot) show(ctx context.Context, to place, parts []core.Part, buttons any) (id string, blocks []any, err error) {
	all := pages(parts)
	for i, p := range all {
		if i > 0 {
			sleep(ctx, second) // Slack wants no more than one a second in a channel
		}
		send := p.blocks
		if i == len(all)-1 && buttons != nil {
			send = append(slices.Clone(send), buttons)
		}
		if to.channel, id, err = b.post(ctx, to, p.text, send); err != nil {
			return "", nil, err
		}
		blocks = p.blocks
	}
	return id, blocks, nil
}

// post returns where the message really is.
func (b Bot) post(ctx context.Context, to place, text string, blocks []any) (channel, id string, err error) {
	in := map[string]string{"channel": to.channel, "text": escape(text), "mrkdwn": "false", "unfurl_links": "false", "unfurl_media": "false"}
	if to.thread != "" {
		in["thread_ts"] = to.thread
	}
	if len(blocks) > 0 {
		in["blocks"] = encode(blocks)
	}
	var out struct{ Channel, TS string }
	err = b.Client.call(ctx, "chat.postMessage", in, &out)
	return out.Channel, out.TS, err
}

// close takes the buttons of a message away, and writes below it what became of them.
func (b Bot) close(ctx context.Context, channel, id string, blocks []any, became string) {
	if became != "" {
		blocks = append(slices.Clone(blocks), note(became))
	}
	if len(blocks) > 0 {
		b.Client.try(ctx, "chat.update", map[string]string{"channel": channel, "ts": id, "text": escape(became), "blocks": encode(blocks)})
	}
}

// say is for texts without anything else. It returns an error only if ctx ended: if Slack refuses an answer, the
// message must not be handled again.
func (b Bot) say(ctx context.Context, to place, text string) error {
	for i, piece := range split(text, maxPiece) {
		if i > 0 {
			sleep(ctx, second)
		}
		if _, _, err := b.post(ctx, to, piece, nil); err != nil {
			if ctx.Err() == nil {
				log.Print(err)
			}
			break
		}
	}
	return ctx.Err()
}

// Say is a remind.Say. A text goes back to the thread that it belongs to. If that one is gone, others can read it, or
// it was from somewhere else, it goes to the owner directly, and begins a conversation there.
func (b Bot) Say(ctx context.Context, conversation, text string) (string, error) {
	to := where(conversation)
	err := error(refusal{why: "no thread"})
	if to.channel != "" && (strings.HasPrefix(to.channel, "D") || b.mine(ctx, to.channel)) {
		_, _, err = b.post(ctx, to, text, nil)
	}
	if ctx.Err() == nil && refused(err) {
		to = place{channel: b.Owner}
		to.channel, to.thread, err = b.post(ctx, to, text, nil)
	}
	if err != nil {
		return "", err
	}
	b.Agent.Told(to.talk(), text)
	return to.talk(), nil
}

func (b Bot) mine(ctx context.Context, channel string) bool {
	me, err := b.Client.me(ctx)
	return err == nil && b.alone(ctx, channel, me)
}
