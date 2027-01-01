package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"time"
)

// Talks is where conversations wait until somebody comes back to them, also after a restart.
// A state is for this package alone, and an ID means something only to the way in that made it up.
// Every implementation must pass coretest.Talks.
type Talks interface {
	Talk(ctx context.Context, id string) (state []byte, err error) // nil if there is none
	// SaveTalk puts state in the place of was, which is what Talk gave. If something else is there by now, it changes
	// nothing and returns ErrChanged. A nil state takes the conversation away.
	SaveTalk(ctx context.Context, id string, was, state []byte) error
	Talks(ctx context.Context) (ids []string, err error) // the one that was saved last comes first
}

// conversation is all that belongs to one conversation and to no other. Memory, tools and models are for all of them.
type conversation struct {
	id    string
	saved []byte // what Talks has of it
	talk  talk
	offer *offer // these two wait in this program only. After a restart, waited says that there was one
	asked *asked

	waited  bool
	failed  bool     // the model gave no answer last time
	answers string   // the name of the model that has read it last
	before  string   // and of the one that the person knows about, see changed
	drove   bool     // whether the first of them called the tools itself
	begins  []string // see ran
	long    string   // what a tool said last, see more
	news    []string // what the person got since without asking, see Told
}

// The form in which a conversation is saved.
type savedTalk struct {
	Name    string      `json:"name"`
	Count   int         `json:"count"`
	Read    int         `json:"read"`
	Lost    bool        `json:"lost,omitempty"`
	Short   bool        `json:"short,omitempty"`
	Old     []savedTurn `json:"old,omitempty"`
	Turns   []savedTurn `json:"turns"`
	Waits   bool        `json:"waits,omitempty"`
	Failed  bool        `json:"failed,omitempty"`
	Answers string      `json:"answers,omitempty"`
	Before  string      `json:"before,omitempty"`
	Drove   bool        `json:"drove,omitempty"`
	Begins  []string    `json:"begins,omitempty"`
	Long    string      `json:"long,omitempty"`
	News    []string    `json:"news,omitempty"`
}

type savedTurn struct {
	Number   int            `json:"number"`
	Sees     int            `json:"sees,omitempty"`
	Said     string         `json:"said,omitempty"`
	Answer   string         `json:"answer"`
	Messages []savedMessage `json:"messages,omitempty"`
	Items    []int64        `json:"items,omitempty"`
	Own      int64          `json:"own,omitempty"`
	Outside  bool           `json:"outside,omitempty"`
	Done     bool           `json:"done,omitempty"`
	Shown    []savedShown   `json:"shown,omitempty"`
}

type savedShown struct {
	Tool string `json:"tool"`
	Args string `json:"args,omitempty"`
	Text string `json:"text"`
}

type savedMessage struct {
	Role  Role        `json:"role"`
	Text  string      `json:"text,omitempty"`
	ID    string      `json:"id,omitempty"`
	Calls []savedCall `json:"calls,omitempty"`
}

type savedCall struct {
	ID   string `json:"id"`
	Tool string `json:"tool"`
	Args string `json:"args"` // as text, because a model can write anything, and it has to come back as it was
}

func (c *conversation) state() ([]byte, error) {
	t := &c.talk
	if len(t.turns)+len(t.old)+len(c.news) == 0 {
		return nil, nil
	}
	return json.Marshal(savedTalk{Name: t.name, Count: t.count, Read: t.read, Lost: t.lost, Short: t.short, Old: save(t.old), Turns: save(t.turns),
		Waits: c.asked != nil || c.offer != nil && c.offer.last, Failed: c.failed, Answers: c.answers, Before: c.before, Drove: c.drove,
		Begins: c.begins, Long: c.long, News: c.news})
}

// restore puts a state into a conversation. What waits only in this program stays as it is.
func (c *conversation) restore(state []byte) error {
	var s savedTalk
	if state != nil {
		if err := json.Unmarshal(state, &s); err != nil {
			return err
		}
	}
	c.saved = state
	c.talk = talk{name: s.Name, count: s.Count, read: min(s.Read, len(s.Turns)), lost: s.Lost, short: s.Short, old: load(s.Old), turns: load(s.Turns)}
	c.failed, c.answers, c.before, c.drove = s.Failed, s.Answers, s.Before, s.Drove
	c.begins, c.long, c.news = s.Begins, s.Long, s.News
	c.waited = s.Waits && c.asked == nil && c.offer == nil
	return nil
}

func save(turns []turn) (all []savedTurn) {
	for _, t := range turns {
		one := savedTurn{Number: t.number, Sees: t.sees, Said: t.said, Answer: t.answer, Items: t.items, Own: t.own, Outside: t.outside, Done: t.done}
		for _, m := range t.messages {
			to := savedMessage{Role: m.Role, Text: m.Text, ID: m.ID}
			for _, c := range m.Calls {
				to.Calls = append(to.Calls, savedCall{c.ID, c.Tool, string(c.Args)})
			}
			one.Messages = append(one.Messages, to)
		}
		for _, s := range t.shown {
			one.Shown = append(one.Shown, savedShown{s.Tool, s.Asked, s.Text})
		}
		all = append(all, one)
	}
	return all
}

func load(turns []savedTurn) (all []turn) {
	for _, t := range turns {
		one := turn{number: t.Number, sees: t.Sees, said: t.Said, answer: t.Answer, items: t.Items, own: t.Own, outside: t.Outside, done: t.Done}
		for _, m := range t.Messages {
			to := Message{Role: m.Role, Text: m.Text, ID: m.ID}
			for _, c := range m.Calls {
				to.Calls = append(to.Calls, Call{ID: c.ID, Tool: c.Tool, Args: json.RawMessage(c.Args)})
			}
			one.messages = append(one.messages, to)
		}
		for _, s := range t.Shown {
			one.shown = append(one.shown, Seen{Tool: s.Tool, Asked: s.Args, Text: s.Text})
		}
		all = append(all, one)
	}
	return all
}

// enter makes one conversation the current one.
func (a *Agent) enter(ctx context.Context, id string) error {
	if a.open == nil {
		a.open = map[string]*conversation{}
	}
	c := a.open[id]
	if c == nil {
		c = &conversation{id: id}
	}
	if a.Talks != nil {
		// Every time, because another way in can have changed it: somebody may want something forgotten.
		state, err := a.Talks.Talk(ctx, id)
		if err != nil {
			return err
		}
		if err := c.restore(state); err != nil {
			log.Printf("conversation %s can't be read, so it starts again: %v", id, err)
			c.restore(nil)
			c.saved = state
		}
	}
	a.open[id], a.conversation = c, c
	return nil
}

// leave saves the current conversation. An answer isn't lost because that fails.
func (a *Agent) leave(ctx context.Context) {
	if a.Talks == nil {
		return
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	c := a.conversation
	c.waited = false
	state, err := c.state()
	if err == nil && !bytes.Equal(state, c.saved) {
		err = a.Talks.SaveTalk(ctx, c.id, c.saved, state)
	}
	if err != nil { // with ErrChanged, something was forgotten meanwhile, and this message may still have it
		log.Printf("the last message of conversation %s is not saved: %v", c.id, err)
	}
	if c.offer == nil && c.asked == nil { // nothing waits in this program, and the rest is saved
		delete(a.open, c.id)
	}
	a.spread(ctx)
}

const maxNews = 20 // nobody may write for months

// Told adds something to a conversation that the person got there without asking, such as a reminder that came.
// It may be called at any time. The model sees it with the next message.
func (a *Agent) Told(id, text string) {
	a.mu.Lock()
	if a.told == nil {
		a.told = map[string][]string{}
	}
	all := append(a.told[id], text)
	a.told[id] = all[max(0, len(all)-maxNews):]
	a.mu.Unlock()
	a.write(Entry{At: time.Now(), Answer: text})
	if a.turn.TryLock() { // otherwise a message is being answered, and that does it at its end
		defer a.turn.Unlock()
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		a.spread(ctx)
	}
}

// spread puts what was told into the conversations that are saved, so that it is there after a restart too.
func (a *Agent) spread(ctx context.Context) {
	if a.Talks == nil {
		return
	}
	a.mu.Lock()
	told := a.told
	a.told = nil
	a.mu.Unlock()
	for id, news := range told {
		err := change(ctx, a.Talks, id, func(c *conversation) {
			all := append(c.news, news...)
			c.news = all[max(0, len(all)-maxNews):]
		})
		if err != nil {
			log.Printf("conversation %s doesn't get to know about a reminder: %v", id, err)
		}
	}
}

// change changes a conversation that is saved. A yes that somebody waits for there still counts.
func change(ctx context.Context, talks Talks, id string, how func(*conversation)) error {
	for {
		state, err := talks.Talk(ctx, id)
		if err != nil {
			return err
		}
		c := &conversation{id: id}
		if err := c.restore(state); err != nil {
			c.restore(nil) // nobody can say what is in there
		}
		waits := c.waited
		if how(c); waits {
			c.offer = &offer{last: true} // only for state
		}
		next, err := c.state()
		if err != nil || bytes.Equal(next, state) {
			return err
		}
		if err := talks.SaveTalk(ctx, id, state, next); !errors.Is(err, ErrChanged) {
			return err
		}
	}
}

// listen puts what the person was told into the conversation, before their next message.
func (a *Agent) listen() {
	a.mu.Lock()
	news := append(a.news, a.told[a.id]...)
	delete(a.told, a.id)
	a.mu.Unlock()
	a.news = nil
	for _, text := range news {
		a.ran(text)
		a.step(Step{Told: text})
		a.talk.meanwhile("", Outcome{Text: text})
	}
}

// failure is for a message that got no answer. The model may be out of reach for a moment, so the conversation stays
// as it was. If that happens twice in a row, it may be the conversation that the model chokes on.
func (c *conversation) failure() string {
	if c.failed {
		c.talk.hide(len(c.talk.turns))
	}
	c.failed = !c.failed
	return noAnswer
}

// forget takes an item out of a conversation, and says how many messages went. See Erasing.
func (c *conversation) forget(i Item) (gone int) {
	erase, says := Erasing(i), mentions(i.Text)
	drop := func(t turn) bool {
		words := ""
		for _, m := range t.messages {
			words += "\n" + m.Text
			for _, call := range m.Calls {
				words += "\n" + string(call.Args)
			}
		}
		for _, s := range t.shown {
			words += "\n" + s.Text + "\n" + s.Asked
		}
		if !erase(Entry{Talk: "x", Number: t.number, Sees: t.sees, Said: t.said, Answer: t.answer, Read: words, Items: append(slices.Clone(t.items), t.own)}) {
			return false
		}
		gone++
		return true
	}
	c.talk.old = slices.DeleteFunc(c.talk.old, drop)
	unread := slices.Clone(c.talk.turns[c.talk.read:])
	c.talk.turns = slices.DeleteFunc(c.talk.turns[:c.talk.read], drop)
	c.talk.read = len(c.talk.turns)
	c.talk.turns = append(c.talk.turns, slices.DeleteFunc(unread, drop)...)
	c.begins = slices.DeleteFunc(c.begins, says)
	c.news = slices.DeleteFunc(c.news, says)
	if says(c.long) {
		c.long = ""
	}
	return gone
}

// Forget takes an item out of every conversation that is saved, and returns how many messages went with it.
func Forget(ctx context.Context, talks Talks, i Item) (gone int, err error) {
	ids, err := talks.Talks(ctx)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		n := 0
		if err := change(ctx, talks, id, func(c *conversation) { n = c.forget(i) }); err != nil {
			return gone, err
		}
		gone += n
	}
	return gone, nil
}
