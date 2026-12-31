package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxSteps  = 4 // answers of the model to one message, tool calls included
	maxWrong  = 2 // calls that Check refused, before the harness gives up
	maxRecall = 3 // items from memory that go along with a message
)

// Agent is one conversation, and the loop that drives it. It handles one message at a time.
// The parts are its fields. Agents may share the parts.
type Agent struct {
	Memory Memory
	Tools  []Tool
	Model  Model  // nil means no model: commands and start words still work
	About  string // who the model is, in a sentence or two
	Room   int    // about how many bytes the model can read at once. 0 means 4400, for a context of 2,048 tokens

	// Calls lets the model choose tools by itself, with tool calls. A model has to be good enough for it.
	// Without it, the program chooses the tool and the model only fills in what the tool needs to know.
	Calls bool

	// Keep puts what the person tells into memory, so that a later conversation can find it. Then a model that
	// says "noted" is right, whatever words it takes. Without it, the program says that nothing was saved.
	Keep bool

	// Kept shows the person that their message was kept, in a way that the model can't write. If it is nil
	// or fails, that stands below the answer.
	Kept func(context.Context) error

	// Pick chooses a tool for a message that names none, if Calls is off. It may be nil.
	Pick Picker

	// Busy shows that the model is working, until its ctx ends. The reply waits for it to return. It may be nil.
	Busy func(ctx context.Context)

	talk  talk
	offer *offer
	asked *asked

	begins []string // see ran

	mu   sync.Mutex
	told []string // see Told
}

// Told adds something to the conversation that the person got without asking, such as a reminder that came.
// It may be called at any time. The model sees it with the next message.
func (a *Agent) Told(text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.told = append(a.told, text)
	a.told = a.told[max(0, len(a.told)-20):] // nobody may write for months
}

// listen puts what the person was told into the conversation, before their next message.
func (a *Agent) listen() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, text := range a.told {
		a.ran(text)
		a.talk.meanwhile("", Outcome{Text: text})
	}
	a.told = nil
}

// asked is a call that waits for an answer to what was Unclear.
type asked struct {
	tool     Tool
	call     Call
	question Unclear
}

// offer is a question that a yes answers: whether to run a call, or whether a message is for a tool.
type offer struct {
	tool Tool
	call Call   // for a tool that Asks
	in   *Input // for a tool that was only guessed
	done bool   // the message in it has an answer already. Without one, it gets it after a no
	last bool   // nothing was said since, so a plain "yes" is enough
}

const yesOrNo = " Answer yes or no."

// Input is what the person wrote.
type Input struct {
	Text string
	At   time.Time
	Key  string // the same when a messenger delivers a message again

	typed string // if Text is only a part of it, or an earlier message
	like  Weight
	kept  int64 // the item that it became, see Agent.Keep
}

// said is what the person wrote just now.
func (in Input) said() string { return cmp.Or(in.typed, in.Text) }

// Reply answers one message. It returns an error only if the message has to be handled again.
func (a *Agent) Reply(ctx context.Context, in Input) (string, error) {
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" {
		return "I can only read plain text.", nil
	}
	a.listen()
	if a.offer != nil && a.offer.last {
		switch {
		case isYes(in.Text):
			return a.accept(ctx, in)
		case isNo(in.Text):
			return a.refuse(ctx, in)
		}
		a.offer.last = false
	} else if isYes(in.Text) && len(a.talk.turns) == 0 && a.asked == nil {
		return noQuestion, nil // after a restart, for example. The model would play along
	}
	if strings.HasPrefix(in.Text, "/") {
		return a.command(ctx, in)
	}
	if tool := Started(in.Text, a.Tools); tool != nil {
		a.asked = nil
		return a.start(ctx, tool, in)
	}
	if a.asked != nil {
		if answer, err := a.answered(ctx, in); err != nil || answer != "" {
			return answer, err
		}
	}
	if a.Pick != nil && !a.Calls {
		tool, sure, err := a.Pick.Pick(ctx, in.Text, a.Choices())
		if err != nil {
			log.Print("no tool picked: ", err)
		}
		if tool != nil && sure {
			return a.start(ctx, tool, in)
		}
		if in.like, err = a.Pick.Weigh(ctx, in.Text, a.Choices()); err != nil {
			log.Print("not weighed: ", err)
		}
		if tool != nil && Offers(tool, in.Text) && !(a.Keep && tool.About().Keeps && in.tells()) {
			question := a.guess(tool, in)
			a.talk.meanwhile(in.Text, Outcome{Text: question, Unclear: true})
			// The guess can be wrong, and then the words would be lost.
			return question + a.receipt(ctx, a.offer.in, a.keep(ctx, a.offer.in), nil), nil
		}
	}
	return a.converse(ctx, in, nil, nil)
}

const noQuestion = "I'm not waiting for a yes any more. Write again what you want, and I'll do it."

// These lists are of words, because a yes has to be certain.
var (
	yesWords = []string{"yes", "yeah", "yep", "yup", "sure", "ok", "okay", "please", "do", "այո", "հա", "да", "ага", "давай", "👍"}
	noWords  = []string{"no", "nope", "nah", "ոչ", "չէ", "нет", "👎"}
)

func isYes(text string) bool { return short(text, yesWords, 4) }
func isNo(text string) bool  { return short(text, noWords, 3) }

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
			return a.start(ctx, tool, in)
		}
	}
	return "I don't know /" + name + ".\n\n" + a.help(), nil
}

// Choices is everything that a message can be for: the tools, and the list of them.
func (a *Agent) Choices() []Tool { return append(slices.Clone(a.Tools), help{a}) }

// Clash says whether two tools want the same command, or one wants a command of the harness.
func (a *Agent) Clash() error {
	taken := map[string]bool{"new": true, "yes": true, "start": true}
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
	return About{Name: "help", What: "Show what I can do.",
		Examples: []string{"what can you do?", "which tools can you use?", "show me your commands", "what are your features?", "how can you help me?"},
		Others:   []string{"I need tools to fix the sink", "what can I do about a cold?", "can you help me write a letter?"}}
}

func (help) Check(context.Context, Call) (string, error) { return "Show what I can do", nil }

func (h help) Run(context.Context, Call) (Outcome, error) {
	return Outcome{Text: h.a.help(), Final: true}, nil
}

func (a *Agent) help() string {
	text := "Write to me as you would to anyone. These also work:\n"
	for _, tool := range a.Tools {
		text += "\n/" + tool.About().Name + " - " + tool.About().What
	}
	text += "\n/new - Forget this conversation, but not what is in memory."
	if a.Keep {
		text += "\n\nWhat you tell me is kept, and gets a mark. /find shows it."
	}
	return text
}

// start runs a tool that the person or the program chose. Only a tool with Args needs the model for it.
func (a *Agent) start(ctx context.Context, tool Tool, in Input) (string, error) {
	if len(tool.About().Args) > 0 {
		if in.Text == "" {
			return "Say more after /" + tool.About().Name + ". " + tool.About().What, nil
		}
		return a.converse(ctx, in, tool, nil)
	}
	call := Call{Tool: tool.About().Name, Text: in.Text, At: in.At, Key: in.Key}
	outcome, wrong, err := a.use(ctx, tool, call)
	if err != nil {
		return "", err
	}
	if wrong != nil {
		outcome = Outcome{Text: sentence(wrong.Error()), Unclear: true}
	}
	if outcome.Gone != 0 {
		a.talk.forget(outcome.Gone)
	} else {
		a.talk.meanwhile(in.said(), outcome)
	}
	return outcome.Text, nil
}

// converse is the loop: the model answers or asks for a tool, the tool's answer goes back to the model,
// until there is something to tell the person. With a tool, the first answer is the filled-in form for it.
// refused is a tool that the person did not want for this message.
func (a *Agent) converse(ctx context.Context, in Input, tool, refused Tool) (_ string, err error) {
	recalled, err := a.recall(ctx, in)
	if err != nil {
		return "", err
	}
	if a.Model == nil {
		if len(recalled) == 0 {
			return "I have no model to talk with, and nothing in memory fits.\n\n" + a.help(), nil
		}
		return "I have no model to talk with, but this is in memory:\n" + list(recalled), nil
	}

	sent, along := a.compose(in.Text, recalled, tool)
	a.talk.begin(in.Text, sent, along)
	defer func() {
		if err != nil { // the message comes again, so it must not be in the conversation yet
			a.talk.drop()
		}
	}()
	form := tool != nil
	// A model that has seen itself write a form writes one again, as an answer to anything.
	// So a form leaves the conversation, and only what came of it stays.
	done := func(o Outcome) string {
		if form {
			a.talk.drop()
			a.talk.meanwhile(in.said(), o)
			return o.Text
		}
		return a.talk.end(o.Text)
	}
	wrong, ran := 0, false
	for range maxSteps {
		p := Prompt{System: a.system(), Messages: a.talk.messages()}
		if a.Calls {
			for _, t := range a.Tools {
				if about := t.About(); len(about.Examples) > 0 {
					p.Tools = append(p.Tools, about)
				}
			}
		}
		if tool != nil {
			p.Form = tool.About().Args
		}
		m, err := a.next(ctx, p)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			log.Print("model: ", err)
			a.talk = talk{} // in case the conversation is what the model choked on
			return "The model gave no answer. Try again in a minute." + under(recalled), nil
		}
		m.Role = FromModel
		if tool != nil { // the form is the call
			m.Calls = nil
			a.talk.add(m)
			m.Calls = []Call{{Tool: tool.About().Name, Args: json.RawMessage(m.Text)}}
		} else {
			a.talk.add(m)
		}
		if len(m.Calls) == 0 {
			kept, receipt, text := a.keep(ctx, &in), "", m.Text
			if !ran {
				text = a.honest(m.Text, in, len(recalled) > 0, refused)
			}
			if !ran || kept {
				receipt = a.receipt(ctx, &in, kept, refused)
			}
			if form { // the answer stays, and the form goes
				a.talk.turns[len(a.talk.turns)-1].messages = []Message{{Role: FromPerson, Text: clean(in.Text)}, {Role: FromModel, Text: text}}
			}
			if !IsQuestion(in.Text) {
				recalled = nil // below a question they show where the answer is from
			}
			return a.talk.end(text) + receipt + under(recalled), nil
		}

		var final []string
		var last Outcome
		for _, call := range m.Calls {
			call.Text, call.At, call.Key = in.Text, in.At, in.Key
			if len(m.Calls) > 1 && call.Key != "" {
				call.Key += ":" + call.Tool + ":" + string(call.Args)
			}
			outcome, bad, err := a.find(ctx, call)
			if err != nil {
				return "", err
			}
			var unclear Unclear
			if errors.As(bad, &unclear) {
				return done(Outcome{Text: string(unclear), Unclear: true}), nil
			}
			if bad != nil {
				outcome.Text = "This call is wrong: " + bad.Error() + ". Try once more."
				if wrong++; wrong == maxWrong {
					return done(Outcome{Text: "I could not do that: " + bad.Error() + ".", Unclear: true}), nil
				}
			} else {
				ran = true
			}
			if outcome.Final {
				final, last = append(final, outcome.Text), outcome
			}
			if !outcome.Final || !form {
				a.talk.add(Message{Role: FromTool, Text: clean(outcome.Text), ID: call.ID})
			}
			if bad == nil {
				tool = nil // the form was good
			}
		}
		if len(final) > 0 {
			last.Text = strings.Join(final, "\n\n")
			return done(last), nil
		}
	}
	return done(Outcome{Text: "I stopped after " + strconv.Itoa(maxSteps) + " steps without an answer. Try to ask in another way."}), nil
}

// tells says whether there is something in a message that may be worth finding again. A question isn't:
// it would be found in place of the answer. Everything else counts, also "recommend me a book": what is
// a fact and what is a request can't be told apart well enough, and a lost fact is worse than a useless one.
func (in Input) tells() bool {
	return !in.like.Small && !IsQuestion(in.Text) && len(Words(in.Text)) > 1
}

// keep saves what the person told, and says whether it did that just now.
func (a *Agent) keep(ctx context.Context, in *Input) bool {
	if !a.Keep || !in.tells() || utf8.RuneCountInString(in.Text) > MaxText {
		return false
	}
	saved := in.kept == 0
	if saved {
		i := Item{Kind: Said, Text: in.Text, At: in.At}
		if in.Key != "" {
			i.Key = "said:" + in.Key
		}
		id, err := a.Memory.Save(ctx, i)
		if err != nil {
			log.Print("not kept: ", err) // no reason to lose the answer
			return false
		}
		in.kept = id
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
		return fmt.Sprintf("\n\nKept as %d. Undo: /forget_%d", in.kept, in.kept)
	}
	i := slices.IndexFunc(a.Tools, func(t Tool) bool { return t.About().Keeps })
	asked := a.offer != nil && a.offer.last // one offer is enough
	if in.kept != 0 || !in.tells() || i < 0 || asked || refused != nil && refused.About().Keeps {
		return ""
	}
	a.offer = &offer{tool: a.Tools[i], in: in, done: true}
	return "\n\nI haven't saved this. /yes saves it."
}

// IsQuestion says whether a text asks something.
func IsQuestion(text string) bool { return strings.ContainsAny(text, "?՞") }

// find looks up the tool of a call that the model made, and uses it.
func (a *Agent) find(ctx context.Context, call Call) (Outcome, error, error) {
	for _, tool := range a.Tools {
		if about := tool.About(); about.Name == call.Tool {
			if err := fits(about.Args, call.Args); err != nil {
				return Outcome{}, err, nil
			}
			return a.use(ctx, tool, call)
		}
	}
	return Outcome{}, fmt.Errorf("there is no tool %q", call.Tool), nil
}

// use checks a call and runs it, or asks first. wrong is what is wrong with the call.
func (a *Agent) use(ctx context.Context, tool Tool, call Call) (_ Outcome, wrong, err error) {
	would, wrong := tool.Check(ctx, call)
	if wrong != nil {
		if ctx.Err() != nil {
			return Outcome{}, nil, ctx.Err()
		}
		var question Unclear
		if errors.As(wrong, &question) {
			a.asked = &asked{tool: tool, call: call, question: question}
		}
		return Outcome{}, wrong, nil
	}
	if tool.About().Asks {
		a.offer = &offer{tool: tool, call: call, last: true}
		return Outcome{Text: would + ". Should I?" + yesOrNo, Final: true, Unclear: true}, nil, nil
	}
	outcome, err := a.run(ctx, tool, call)
	return outcome, nil, err
}

func (a *Agent) run(ctx context.Context, tool Tool, call Call) (Outcome, error) {
	outcome, err := tool.Run(ctx, call)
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
		answer, err := a.start(ctx, was.tool, in)
		if err != nil {
			a.offer = was
		}
		return answer, err
	}
	outcome, err := a.run(ctx, was.tool, was.call)
	if err != nil {
		a.offer = was
		return "", err
	}
	a.talk.meanwhile(yes.Text, outcome)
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
	answer, err := a.converse(ctx, *was.in, nil, was.tool)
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

// recall finds what may help with a message. What was only said some time ago has to fit better than
// a note: nearer than any tool, and nearer than small talk is. Otherwise "is the server too warm?" gets last week's
// hot bus, and a small model makes an answer of it.
func (a *Agent) recall(ctx context.Context, in Input) ([]Item, error) {
	found, err := a.Memory.Search(ctx, in.Text, 3*maxRecall, Note, Said)
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(i Item) bool {
		if i.Near == 0 { // found by its words
			return i.Kind == Said && !IsQuestion(in.Text)
		}
		return i.Kind == Said && i.Near <= in.like.General
	})
	pinned, err := a.Memory.List(ctx, Pinned)
	return append(found[:min(len(found), maxRecall)], pinned...), err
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
	m, err := a.Model.Next(ctx, p)
	if err == nil && len(m.Calls) == 0 && strings.TrimSpace(m.Text) == "" {
		err = errors.New("empty answer")
	}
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

func (i Item) String() string {
	text := i.Text
	if i.Kind == Said {
		text = "You said: " + text
	}
	return fmt.Sprintf("[%d] %s  %s", i.ID, i.At.Format(time.DateOnly), text)
}

func sentence(text string) string {
	if strings.HasSuffix(text, "?") || strings.HasSuffix(text, ".") {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:] + "."
}
