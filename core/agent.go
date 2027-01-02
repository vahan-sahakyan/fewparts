package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxRecall = 3 // items from memory that go along with a message
)

// Agent is the loop that drives conversations. It handles one message at a time.
// The parts are its fields. Agents may share the parts.
type Agent struct {
	Memory Memory
	Tools  []Tool
	Model  Model  // nil means no model: commands and start words still work
	About  string // who the model is, in a sentence or two
	Room   int    // about how many bytes the model can read at once. 0 means 4400, for a context of 2,048 tokens

	// Drives lets the model call tools by itself, read what they say and go on. A model has to be good enough for it.
	// Without it, the program picks the tool, and the model only talks. If Model is a Switch, that says it for each one.
	Drives bool

	Talks   Talks  // where conversations wait. If it is nil, they are gone after a restart
	Log     Log    // where whole conversations are kept, for the person. It may be nil
	Version string // of the program, for the Log

	Self string // what this program is and where it runs, for the person and the model

	// Keep puts what the person tells into memory, so that a later conversation can find it. Then a model that
	// says "noted" is right, whatever words it takes. Without it, the program says that nothing was saved.
	Keep bool

	// Kept shows the person that their message was kept, in a way that the model can't write. If it is nil
	// or fails, that stands below the answer.
	Kept func(context.Context) error

	// Pick chooses a tool for a message that names none, if the model doesn't drive. If it does, Pick is a second
	// opinion: the model gets one hint if it answers without the tool that looks right. It may be nil.
	Pick Picker

	// Busy shows that the model is working, until its ctx ends. The reply waits for it to return. It may be nil.
	Busy func(ctx context.Context)

	*conversation // the one that is being talked in
	open          map[string]*conversation
	undo          []string // the commands that take back what this message did
	spoken

	entry  Entry // for the Log, about the message that is being answered
	with   Model // what takes this message
	traits Traits
	pinned []Item // see system

	turn sync.Mutex // held while a message is answered
	mu   sync.Mutex
	told map[string][]string // for each conversation, see Told
}

// asked is a call that waits for an answer to what was Unclear.
type asked struct {
	tool     Tool
	call     Call
	question Unclear
	answers  []string // if there are only a few, see OneOf
	id       string   // see choices
}

// offer is a question that a yes answers: whether to run a call, or whether a message is for a tool.
type offer struct {
	tool Tool
	call Call   // for a tool that Asks
	in   *Input // for a tool that was only guessed
	done bool   // the message in it has an answer already. Without one, it gets it after a no
	last bool   // nothing was said since, so a plain "yes" is enough
	id   string // see choices
}

// Input is what the person wrote.
type Input struct {
	Text string
	At   time.Time
	Key  string // the same when a messenger delivers a message again
	To   string // the question that this answers, if the person took a Choice. It answers that one or nothing
	Talk string // the conversation that it belongs to. Every other one has a context of its own

	// Sites are words in Text that the messenger takes for web addresses, although they have no https:// in front, like
	// example.com. It knows all the endings, and this program doesn't. But notes.md looks the same.
	Sites []string

	typed string // if Text is only a part of it, or an earlier message
	like  Weight
	kept  int64 // the item that it became, see Agent.Keep
	reply bool  // to a question of the program, so there is nothing in it to find again
}

// said is what the person wrote just now.
func (in Input) said() string { return cmp.Or(in.typed, in.Text) }

// Reply is Answer for a way in that has nothing but text.
func (a *Agent) Reply(ctx context.Context, in Input) (string, error) {
	answer, err := a.Answer(ctx, in)
	return answer.Text, err
}

// Answer answers one message. It returns an error only if the message has to be handled again.
func (a *Agent) Answer(ctx context.Context, in Input) (Answer, error) {
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		return Answer{Text: "I can only read plain text."}, nil
	}
	a.turn.Lock()
	defer a.turn.Unlock()
	if in.To != "" {
		c := a.asking(in.To)
		if c == nil {
			return Answer{Text: noQuestion}, nil
		}
		in.Talk = c.id
	}
	if err := a.enter(ctx, in.Talk); err != nil {
		return Answer{}, err
	}
	began := time.Now()
	if a.talk.name == "" {
		a.talk.name = strings.TrimSpace(in.Talk + " " + began.Format("20060102-150405.000000"))
	}
	a.talk.count++
	a.entry = Entry{At: in.At, Talk: a.talk.name, Number: a.talk.count, Said: in.Text}
	a.undo, a.spoken = nil, spoken{}
	defer a.leave(ctx)
	answer, err := a.reply(ctx, in)
	if err != nil {
		return Answer{}, err // it comes again, and then it gets its entry
	}
	slices.Sort(a.entry.Items)
	a.entry.Items = slices.Compact(a.entry.Items)
	a.entry.Answer, a.entry.Seconds = answer, seconds(time.Since(began))
	a.write(a.entry)
	return a.choices(answer), nil
}

func (a *Agent) reply(ctx context.Context, in Input) (string, error) {
	a.listen()
	if in.To != "" && a.offer != nil {
		a.offer.last = a.offer.id == in.To // it says which one is meant, whatever was said since
	}
	if a.offer != nil && a.offer.last {
		switch {
		case a.offer.allows() && only(in.Text, alwaysWords) || a.offer.in == nil && only(in.Text, nil):
			return a.accept(ctx, in)
		case a.offer.in == nil && isYes(in.Text): // "please don't" and "ok, but not now" begin like a yes
			in.reply = true
		case isYes(in.Text):
			return a.accept(ctx, in)
		case isNo(in.Text):
			return a.refuse(ctx, in)
		}
		a.offer.last = false
	} else if isYes(in.Text) && (len(a.talk.turns) == 0 || a.waited) && a.asked == nil {
		return noQuestion, nil // after a restart, for example. The model would play along
	}
	if strings.HasPrefix(in.Text, "/") {
		return a.command(ctx, in)
	}
	if a.asked != nil && Started(in.Text, a.Tools) == nil {
		if answer, err := a.answered(ctx, in); err != nil || answer != "" {
			return answer, err
		}
	}
	a.asked = nil
	for range 3 { // a model that is gone makes room for the next one
		a.turnTo(ctx)
		if !a.traits.Drives {
			return a.follow(ctx, in)
		}
		answer, gone, err := a.drive(ctx, in, nil)
		if err != nil || !gone {
			return answer, err
		}
	}
	return a.failure(), nil
}

const noAnswer = "The model gave no answer. Try again in a minute."

// turnTo finds the model for this message.
func (a *Agent) turnTo(ctx context.Context) {
	a.with, a.traits = a.Model, Traits{Drives: a.Drives && a.Model != nil, Room: a.Room}
	if s, ok := a.Model.(Switch); ok {
		a.with, a.traits = s.Now(ctx)
	}
	if a.answers != a.traits.Name || a.drove != a.traits.Drives {
		a.talk.flatten(a.traits.Drives) // the other one may not know what a tool call is
	}
	a.answers, a.drove = a.traits.Name, a.traits.Drives
}

// changed tells the person that another model answers than before. The model doesn't get to see it.
func (a *Agent) changed() string {
	was := a.before
	a.before = a.traits.Name
	if was == "" || was == a.before {
		return ""
	}
	return "\n\n(Now " + a.before + " answers, and not " + was + ".)"
}

// cut tells the person, once in a conversation, that the model doesn't see the beginning any more.
func (a *Agent) cut() string {
	if !a.talk.lost || a.talk.short {
		return ""
	}
	a.talk.short = true
	return "\n\n(This conversation is getting long, so I don't see its beginning any more.)"
}

// follow is the way for a small model: the program picks the tool, and the model only talks.
func (a *Agent) follow(ctx context.Context, in Input) (string, error) {
	if tool := Started(in.Text, a.Tools); tool != nil {
		return a.start(ctx, tool, in, ByProgram)
	}
	if a.Pick != nil {
		tool, sure, err := a.Pick.Pick(ctx, in.Text, a.Choices())
		if err != nil {
			log.Print("no tool picked: ", err)
		}
		if tool != nil {
			a.step(Step{Picked: tool.About().Name, Sure: sure})
		}
		if tool != nil && sure {
			return a.start(ctx, tool, in, ByProgram)
		}
		if in.like, err = a.Pick.Weigh(ctx, in.Text, a.Choices()); err != nil {
			log.Print("not weighed: ", err)
		}
		if tool != nil && Offers(tool, in.Text) && !(a.Keep && tool.About().Keeps && in.tells()) {
			question := a.guess(tool, in)
			a.talk.meanwhile(in.Text, Outcome{Text: question, Unclear: true})
			// The guess can be wrong, and then the words would be lost.
			return question + a.receipt(ctx, a.offer.in, a.keep(ctx, a.offer.in, a.id), nil), nil
		}
	}
	return a.converse(ctx, in, nil)
}

const noQuestion = "I'm not waiting for a yes any more. Write again what you want, and I'll do it."

// These lists are of words, because a yes has to be certain.
var (
	yesWords    = []string{"yes", "yeah", "yep", "yup", "sure", "ok", "okay", "please", "do", "այո", "հա", "да", "ага", "давай", "👍"}
	alwaysWords = []string{"always", "միշտ", "всегда"}
	// These may stand next to a yes, and change nothing about it.
	besides = []string{"it", "that", "go", "ahead", "now", "thanks", "արա", "это", "спасибо"}
	noWords = []string{"no", "nope", "nah", "ոչ", "չէ", "нет", "👎"}
)

func isYes(text string) bool { return short(text, yesWords, 4) }

// only says whether a text is a yes and nothing else, or, with special ones, whether it has one of these in it, too.
// Something that can't be taken back has to go by this.
func only(text string, special []string) bool {
	some := false
	f := strings.Fields(strings.ToLower(text))
	for _, w := range f {
		w = strings.Trim(w, ".,!")
		is := slices.Contains(special, w)
		if !is && !slices.Contains(yesWords, w) && !slices.Contains(besides, w) {
			return false
		}
		some = some || is || len(special) == 0 && (slices.Contains(yesWords, w) || w == "go")
	}
	return some && len(f) <= 5
}

func isNo(text string) bool { return short(text, noWords, 3) }

// short says whether a text is no more than an answer that begins with one of these words.
func short(text string, words []string, most int) bool {
	f := strings.Fields(strings.ToLower(text))
	return len(f) > 0 && len(f) <= most && !IsQuestion(text) && slices.Contains(words, strings.TrimRight(f[0], ".,!"))
}

// Offers says whether to ask about a tool at all. Somebody who tells something doesn't expect
// "Should I look at the server?", unless the tool can see in the message that it may be meant.
func Offers(tool Tool, text string) bool {
	f, ok := tool.(Fitter)
	return tool.About().Offer != "" && (ok && f.Fits(text) || !ok && IsQuestion(text))
}

// guess asks whether a message is for a tool.
func (a *Agent) guess(tool Tool, in Input) string {
	a.offer = &offer{tool: tool, in: &in, last: true}
	return tool.About().Offer + yesOrNo
}

// answered tries a call again with what the person said now. It returns "" if that did not help,
// because then they are talking about something else.
func (a *Agent) answered(ctx context.Context, in Input) (string, error) {
	was := *a.asked
	a.asked = nil
	call := was.call
	call.More = append(slices.Clone(call.More), in.Text)
	call.At = in.At // "in 5 minutes" counts from now
	outcome, wrong, err := a.use(ctx, was.tool, call)
	if err != nil {
		a.asked = &was // the message comes again
		return "", err
	}
	if wrong != nil || a.asked != nil {
		if a.asked == nil || a.asked.question == was.question {
			a.asked = nil
			return "", nil
		}
		outcome = Outcome{Text: string(a.asked.question), Unclear: true}
	}
	a.talk.meanwhile(in.Text, outcome)
	return outcome.Text, nil
}

// command runs what starts with a slash. The person chose the tool, so nobody has to guess.
func (a *Agent) command(ctx context.Context, in Input) (string, error) {
	name, rest := in.Text[1:], ""
	in.typed = in.Text
	if i := strings.IndexFunc(name, unicode.IsSpace); i >= 0 {
		name, rest = name[:i], strings.TrimSpace(name[i:])
	}
	if n, arg, ok := strings.Cut(name, "_"); ok && rest == "" { // one word, so that a tap sends it
		name, rest = n, arg
	}
	switch name = strings.ToLower(name); name {
	case "start":
		name = "help"
	case "new":
		a.talk, a.offer, a.asked = talk{}, nil, nil
		return "A fresh start. What is in memory is still there.", nil
	case "yes":
		if a.offer == nil || rest != "" {
			return noQuestion, nil
		}
		return a.accept(ctx, in)
	}
	for _, tool := range a.Choices() {
		if tool.About().Name == name {
			in.Text = rest
			return a.start(ctx, tool, in, ByName)
		}
	}
	return "I don't know /" + name + ".\n\n" + a.help(ctx), nil
}

// Choices is everything that a message can be for: the tools, and the list of them.
func (a *Agent) Choices() []Tool { return append(slices.Clone(a.Tools), help{a}) }

// Clash says whether two tools want the same command, or one wants a command of the harness.
func (a *Agent) Clash() error {
	taken := map[string]bool{"new": true, "yes": true, "start": true, "more": true}
	for _, tool := range a.Choices() {
		name := tool.About().Name
		if taken[name] {
			return fmt.Errorf("there is a /%s already, so no other tool can have that name", name)
		}
		taken[name] = true
	}
	return nil
}

// help answers what the assistant can do. The list comes from the tools that are there, so it is always true.
type help struct{ a *Agent }

func (help) About() About {
	return About{Name: "help", Does: Looks, What: "Tell what I am, what I may do, which model answers, what is in memory, and list my tools.",
		Examples: []string{"what can you do?", "which tools can you use?", "show me your commands", "what are your features?", "how can you help me?"},
		Others:   []string{"I need tools to fix the sink", "what can I do about a cold?", "can you help me write a letter?"}}
}

func (help) Check(context.Context, Call) (string, error) { return "Show what I can do", nil }

func (h help) Run(ctx context.Context, _ Call) (Outcome, error) {
	return Outcome{Text: h.a.help(ctx), Final: true}, nil
}

// help is made from what is there right now, so it is always true.
func (a *Agent) help(ctx context.Context) string {
	text := ""
	if a.Self != "" {
		text += "I run in " + a.Self + ".\n"
	}
	if s, ok := a.Model.(Switch); ok {
		text += strings.Join(s.Lines(ctx), "\n") + "\n"
	}
	for _, tool := range a.Tools {
		if i, ok := tool.(Introducer); ok {
			text += i.Introduce() + "\n"
		}
	}
	if count := Count(ctx, a.Memory); count != "" {
		text += count + "\n"
	}
	if text != "" {
		text += "\n"
	}
	text += "Write to me as you would to anyone. These also work:\n"
	for _, tool := range a.Tools {
		text += "\n/" + tool.About().Name + " - " + tool.About().What
	}
	text += "\n/new - Forget this conversation, but not what is in memory."
	switch {
	case a.Keep && a.traits.Drives:
		text += "\n\nWhat you tell me is kept if it looks worth it, and then gets a mark. /find shows it."
	case a.Keep:
		text += "\n\nWhat you tell me is kept, and gets a mark. /find shows it."
	}
	return text
}

// Count says how much is in memory. It is empty if that can't be read.
func Count(ctx context.Context, m Memory) string {
	n := map[string]int{}
	for _, kind := range []string{Note, Pinned, Said} {
		all, err := m.List(ctx, kind)
		if err != nil {
			log.Print("not counted: ", err)
			return ""
		}
		n[kind] = len(all)
	}
	return fmt.Sprintf("In memory: %d saved, %d pinned, and %d that you told me in conversation.", n[Note], n[Pinned], n[Said])
}

// start runs a tool that the person or the program chose.
func (a *Agent) start(ctx context.Context, tool Tool, in Input, by By) (string, error) {
	call := Call{Tool: tool.About().Name, By: by, Text: in.Text, At: in.At, Key: in.Key}
	outcome, wrong, err := a.use(ctx, tool, call)
	if err != nil {
		return "", err
	}
	if wrong != nil {
		outcome = Outcome{Text: sentence(wrong.Error()), Unclear: true}
	}
	a.happened(ctx, in.said(), outcome, tool)
	if wrong == nil && !outcome.Unclear {
		a.talk.show(call, outcome)
		a.printed("", outcome, tool)
		a.charted(outcome)
	}
	return outcome.Text, nil
}

// printed notes what of an answer is from outside.
func (a *Agent) printed(head string, o Outcome, by Tool) {
	if about := by.About(); about.Outside {
		a.raw = append(a.raw, output{head: head, text: cmp.Or(o.Brief, o.Text), failed: o.Failed, why: o.Why, by: about.Name})
	}
}

// retried shortens what failed tries of a tool printed, when the next one waits for a yes. The newest says why that is
// needed, and the others would only stand in front of the question.
func (a *Agent) retried(tool string) {
	var left []output
	newest := true
	for i := len(a.raw) - 1; i >= 0; i-- {
		o := a.raw[i]
		if o.by == tool && o.failed {
			if !newest || o.why == "" {
				continue
			}
			o.text, newest = o.why, false
		}
		left = append(left, o)
	}
	slices.Reverse(left)
	a.raw = left
}

func (a *Agent) charted(o Outcome) {
	if o.Chart != nil {
		a.raw = append(a.raw, output{text: o.Chart.Words(), chart: o.Chart})
	}
}

// happened puts what came of a call into the conversation, or takes out what is gone from memory.
func (a *Agent) happened(ctx context.Context, said string, o Outcome, by Tool) {
	if o.Gone.ID != 0 {
		for _, c := range a.open { // the tool took care of the saved ones, but these are ahead of them
			c.forget(o.Gone)
		}
		if a.Talks != nil {
			if state, err := a.Talks.Talk(ctx, a.id); err == nil {
				a.saved = state
			}
		}
		return
	}
	a.talk.meanwhile(said, o)
	a.talk.turns[len(a.talk.turns)-1].outside = by.About().Outside
}

// rest lets another model take over from one that wrote nothing. If a server failed, it does that by itself.
func (a *Agent) rest(why error) {
	if r, ok := a.with.(Resting); ok && errors.Is(why, ErrNoAnswer) {
		r.Rest(why)
	}
}

// converse lets a model that doesn't drive answer a message that is for no tool.
// refused is a tool that the person did not want for this message.
func (a *Agent) converse(ctx context.Context, in Input, refused Tool) (_ string, err error) {
	recalled, err := a.recall(ctx, in)
	if err != nil {
		return "", err
	}
	if a.with == nil {
		if len(recalled) == 0 {
			return "I have no model to talk with, and nothing in memory fits.\n\n" + a.help(ctx), nil
		}
		return "I have no model to talk with, but this is in memory:\n" + list(recalled), nil
	}
	sent, along := a.compose(in.Text, recalled, "")
	a.talk.begin(in.Text, sent, along)
	m, err := a.next(ctx, Prompt{System: a.system(), Messages: a.talk.messages()})
	if err != nil {
		a.talk.drop() // the message comes again, from the messenger or from the person
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		log.Print("model: ", err)
		return a.failure() + under(recalled), nil
	}
	a.talk.add(Message{Role: FromModel, Text: m.Text})
	kept := a.keep(ctx, &in, a.id)
	text := unpictured(a.honest(m.Text, in, len(recalled) > 0, refused))
	receipt := a.receipt(ctx, &in, kept, refused)
	if !IsQuestion(in.Text) {
		recalled = nil // below a question they show where the answer is from
	}
	a.words = text
	return a.talk.end(text) + receipt + under(recalled) + a.cut() + a.changed(), nil
}

// tells says whether there is something in a message that may be worth finding again. A question isn't:
// it would be found in place of the answer. Everything else counts, also "recommend me a book": what is
// a fact and what is a request can't be told apart well enough, and a lost fact is worse than a useless one.
func (in Input) tells() bool {
	return !in.reply && !in.like.Small && !IsQuestion(in.Text) && len(Words(in.Text)) > 1
}

// keep saves what the person told, and says whether it did that just now. talk is the conversation that it is for, or
// empty for all of them: what a program keeps without knowing what it is worth has to stay where it was said.
func (a *Agent) keep(ctx context.Context, in *Input, talk string) bool {
	if !a.Keep || !in.tells() || utf8.RuneCountInString(in.Text) > MaxText {
		return false
	}
	saved := in.kept == 0
	if saved {
		i := Item{Kind: Said, Talk: talk, Text: in.Text, At: in.At}
		if in.Key != "" {
			i.Key = "said:" + in.Key
		}
		id, err := a.Memory.Save(ctx, i)
		if err != nil {
			log.Print("not kept: ", err) // no reason to lose the answer
			return false
		}
		in.kept = id
		a.entry.Items = append(a.entry.Items, id)
	}
	a.talk.turns[len(a.talk.turns)-1].own = in.kept
	return saved
}

// receipt says what became of a message that tells something. It goes by what the program did, and never by
// what the model wrote. The model doesn't get to see receipts, or it would write some too.
func (a *Agent) receipt(ctx context.Context, in *Input, saved bool, refused Tool) string {
	if saved {
		if a.Kept != nil && a.Kept(ctx) == nil {
			return ""
		}
		undo := fmt.Sprintf("/forget_%d", in.kept)
		a.undo = append(a.undo, undo)
		return fmt.Sprintf("\n\nKept as %d. ", in.kept) + undoing(undo)
	}
	i := slices.IndexFunc(a.Tools, func(t Tool) bool { return t.About().Keeps })
	asked := a.offer != nil && a.offer.last // one offer is enough
	if in.kept != 0 || !in.tells() || i < 0 || asked || refused != nil && refused.About().Keeps {
		return ""
	}
	a.offer = &offer{tool: a.Tools[i], in: in, done: true}
	return "\n\nI haven't saved this." + yesSaves
}

// IsQuestion says whether a text asks something.
func IsQuestion(text string) bool { return strings.ContainsAny(text, "?՞") }

// asksOnly says whether a text is a question and nothing else, so nobody wants anything changed: "What does it say?"
// But not "What does it say? Remind me of the date." or "Can you remind me?"
func asksOnly(text string) bool {
	return IsQuestion(text) && !Polite(text) && !slices.ContainsFunc(sentences.FindAllString(text, -1), func(s string) bool { return !IsQuestion(s) })
}

// use checks a call and runs it, or asks first. wrong is what is wrong with the call.
func (a *Agent) use(ctx context.Context, tool Tool, call Call) (_ Outcome, wrong, err error) {
	call.Talk, call.Seen, call.Earlier = a.id, nil, nil
	if call.By == ByModel {
		call.Seen, call.Earlier = a.talk.seen(call.Tool), a.talk.wrote()
		for _, i := range a.pinned {
			call.Seen = append(call.Seen, Seen{Text: i.Text})
		}
	}
	would, wrong := tool.Check(ctx, call)
	if wrong != nil {
		if ctx.Err() != nil {
			return Outcome{}, nil, ctx.Err()
		}
		var question Unclear
		if errors.As(wrong, &question) {
			var few OneOf
			errors.As(wrong, &few)
			a.asked = &asked{tool: tool, call: call, question: question, answers: few.Answers}
			a.called(call, "asked", wrong.Error())
		} else {
			a.called(call, "refused", wrong.Error())
		}
		return Outcome{}, wrong, nil
	}
	w, ok := tool.(Allower)
	if a.mustAsk(tool, call) && !(ok && w.Allowed(ctx, call)) {
		a.offer = &offer{tool: tool, call: call, last: true}
		a.called(call, "asked", would)
		question := would + ". Should I?"
		if strings.HasSuffix(would, "\n") { // it shows something word for word, and nothing may stand behind that
			question = would + "\nShould I?"
		}
		// After a request, one command often needs another, and it stands there word for word. All else has to say why it is here.
		if call.By == ByModel && a.talk.reading() && (!tool.About().Outside || asksOnly(a.talk.turns[len(a.talk.turns)-1].said)) {
			question = "I came to this after I had read the text above, so check that you want it.\n" + question
		}
		if ok && w.Allowable(call) {
			return Outcome{Text: question + yesOrAlways, Final: true, Unclear: true}, nil, nil
		}
		return Outcome{Text: question + yesOrNo, Final: true, Unclear: true}, nil, nil
	}
	outcome, err := a.run(ctx, tool, call)
	return outcome, nil, err
}

// mustAsk says whether a call waits for a yes. A text that the model read may have talked it into something, and
// nobody can tell. So it depends on what is in the conversation, and not on how harmless the call looks.
func (a *Agent) mustAsk(tool Tool, call Call) bool {
	about := tool.About()
	w, ok := tool.(Wanter)
	switch {
	case about.Does == Looks || call.By == ByName:
		return false
	case about.Does == Adds:
		return call.By == ByModel && a.talk.outside() && !(ok && w.Wanted(call))
	}
	return true
}

func (a *Agent) run(ctx context.Context, tool Tool, call Call) (Outcome, error) {
	outcome, err := tool.Run(ctx, call)
	if err == nil {
		how := "ran"
		if outcome.Unclear {
			how = "asked"
		}
		a.called(call, how, outcome.Text)
		if outcome.Saved != 0 {
			a.entry.Items = append(a.entry.Items, outcome.Saved)
		}
		if outcome.Undo != "" {
			a.undo = append(a.undo, outcome.Undo)
		}
	}
	if err == nil && outcome.Unclear {
		a.asked = &asked{tool: tool, call: call, question: Unclear(outcome.Text)}
	} else if err == nil && outcome.Final {
		a.ran(outcome.Text)
	}
	return outcome, err
}

func (a *Agent) accept(ctx context.Context, yes Input) (string, error) {
	was := a.offer
	a.offer = nil
	if was.in != nil {
		in := *was.in
		in.typed = yes.Text
		answer, err := a.start(ctx, was.tool, in, ByProgram)
		if err != nil {
			a.offer = was
		}
		return answer, err
	}
	if w, ok := was.tool.(Allower); ok && was.allows() && only(yes.Text, alwaysWords) {
		if err := w.Allow(ctx, was.call); err != nil {
			a.offer = was
			return "", err
		}
	}
	// What such a tool says is not the end of it. The model that wanted to know goes on from there.
	if was.call.By == ByModel && was.tool.About().Outside {
		if a.turnTo(ctx); a.traits.Drives {
			answer, _, err := a.drive(ctx, yes, was)
			if err != nil {
				a.offer = was
			}
			return answer, err
		}
	}
	outcome, err := a.run(ctx, was.tool, was.call)
	if err != nil {
		a.offer = was
		return "", err
	}
	outcome.Text = cmp.Or(outcome.Brief, outcome.Text)
	a.happened(ctx, yes.Text, outcome, was.tool)
	a.talk.show(was.call, outcome)
	a.printed("", outcome, was.tool)
	return outcome.Text, nil
}

func (a *Agent) refuse(ctx context.Context, no Input) (string, error) {
	was := a.offer
	a.offer = nil
	if was.in == nil || was.done {
		const left = "All right, I left it."
		a.talk.meanwhile(no.Text, Outcome{Text: left, Unclear: true})
		return left, nil
	}
	if n := len(a.talk.turns); n > a.talk.read && a.talk.turns[n-1].said == was.in.Text {
		a.talk.drop() // it was only the question, and now the message gets an answer
	}
	a.turnTo(ctx)
	answer, err := a.converse(ctx, *was.in, was.tool)
	if err != nil {
		a.offer = was
	}
	return answer, err
}

// Started finds the tool that the first words of a message name. This comes before any Picker.
func Started(text string, tools []Tool) Tool {
	for _, tool := range tools {
		if _, ok := After(text, tool.About().Starts); ok {
			return tool
		}
	}
	return nil
}

var polite = []string{"please", "can you", "could you", "will you", "would you"}

// Polite says whether a text begins with a polite way to ask for something: "can you remind me ..."
func Polite(text string) bool {
	_, ok := cutStart(text, polite)
	return ok
}

// After returns what follows one of these starts in a text. A question does not count, unless it is Polite.
func After(text string, starts []string) (rest string, ok bool) {
	asked := IsQuestion(text)
	for rest, ok := cutStart(text, polite); ok; rest, ok = cutStart(text, polite) {
		text, asked = rest, false
	}
	if asked {
		return "", false
	}
	return cutStart(text, starts)
}

func cutStart(text string, starts []string) (rest string, ok bool) {
	for _, start := range starts {
		if len(text) > len(start) && strings.EqualFold(text[:len(start)], start) {
			rest := strings.TrimLeft(text[len(start):], " ,:\t\n")
			if rest != "" && rest != text[len(start):] { // a whole word, and something behind it
				return rest, true
			}
		}
	}
	return "", false
}

// recall finds what may help with a message: what was saved for every conversation, and what was said in this one.
// What was only said some time ago has to fit better than
// a note: nearer than any tool, and nearer than small talk is. Otherwise "is the server too warm?" gets last week's
// hot bus, and a small model makes an answer of it.
func (a *Agent) recall(ctx context.Context, in Input) ([]Item, error) {
	found, err := a.Memory.Search(ctx, in.Text, 200, Note, Said) // many, because most of them can be from other conversations
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(i Item) bool {
		if i.Elsewhere(a.id) {
			return true
		}
		if i.Near == 0 { // found by its words
			return i.Kind == Said && !IsQuestion(in.Text)
		}
		return i.Kind == Said && i.Near <= in.like.General
	})
	pinned, err := a.Memory.List(ctx, Pinned)
	found = found[:min(len(found), maxRecall)]
	for _, i := range append(found[:len(found):len(found)], pinned...) {
		a.entry.Items = append(a.entry.Items, i.ID)
	}
	if a.pinned = pinned; a.traits.Drives {
		return found, err // the pinned ones have a place of their own, see system
	}
	return append(found, pinned...), err
}

// next calls the model, with Busy next to it.
func (a *Agent) next(ctx context.Context, p Prompt) (Message, error) {
	working, stop := context.WithCancel(ctx)
	defer stop()
	quiet := make(chan struct{})
	go func() {
		defer close(quiet)
		if a.Busy != nil {
			a.Busy(working)
		}
	}()
	if len(a.talk.turns) > 0 {
		a.entry.Sees = a.talk.turns[0].number
		a.talk.turns[len(a.talk.turns)-1].sees = a.entry.Sees
	}
	began := time.Now()
	m, err := a.with.Next(ctx, p)
	if err == nil && len(m.Calls) == 0 && strings.TrimSpace(m.Text) == "" {
		err = ErrNoAnswer
	}
	if err == nil {
		a.failed = false
	}
	a.wrote(m, err, time.Since(began))
	stop()
	<-quiet
	return m, err
}

func under(items []Item) string {
	if len(items) == 0 {
		return ""
	}
	return "\n\nFrom memory:\n" + list(items)
}

func list(items []Item) string {
	var lines []string
	for _, i := range items {
		lines = append(lines, i.String())
	}
	return strings.Join(lines, "\n")
}

// Elsewhere says whether an item belongs to another conversation than this one.
func (i Item) Elsewhere(talk string) bool { return i.Talk != "" && i.Talk != talk }

func (i Item) String() string {
	text := i.Text
	switch i.Kind {
	case Said:
		text = "You said: " + text
	case Pinned:
		text += " (pinned)"
	}
	return fmt.Sprintf("[%d] %s  %s", i.ID, i.At.Format(time.DateOnly), text)
}

func sentence(text string) string {
	if strings.HasSuffix(text, "?") || strings.HasSuffix(text, ".") {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:] + "."
}
