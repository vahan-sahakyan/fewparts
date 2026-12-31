package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

const (
	maxSteps = 20              // answers of the model to one message, tool calls included
	maxWrong = 3               // calls that Check refused, before the harness gives up
	maxDrive = 3 * time.Minute // for one message. After that, the person gets what there is
)

// drive lets the model decide: it calls tools, reads what they say, and goes on until it has an answer.
// The person gets that answer, and below it, word for word, what the tools said.
// gone means that the model failed before any tool ran, so another one can start over with the message.
// After a tool ran nobody starts over, or it could run twice.
func (a *Agent) drive(ctx context.Context, in Input) (_ string, gone bool, err error) {
	hint := a.look(ctx, &in)
	recalled, err := a.recall(ctx, in)
	if err != nil {
		return "", false, err
	}
	sent, along := a.compose(in.Text, recalled)
	a.talk.begin(in.Text, sent, along)
	defer func() {
		if err != nil { // the message comes again, so it must not be in the conversation yet
			a.talk.drop()
		}
	}()
	limited, stop := context.WithTimeout(ctx, maxDrive)
	defer stop()

	var ran []string   // the tools that did something
	var shown []string // what they said, for the person
	var last Outcome   // the newest thing that was saved
	done := map[string]bool{}
	answer := func(text string) string {
		a.talk.turns[len(a.talk.turns)-1].done = len(ran) > 0
		if last.Saved != 0 {
			a.talk.turns[len(a.talk.turns)-1].own = last.Saved
		}
		return a.talk.end(strings.TrimSpace(strings.Join(append([]string{strings.TrimSpace(text)}, shown...), "\n\n")))
	}
	first, at, wrong := "", 0, 0 // the answer that got a remark from the program, and where that stands
	// end is for whatever the model didn't write itself. Every call needs a result, or some servers refuse the conversation.
	end := func(text string, open []Call) string {
		for _, call := range open {
			a.result(call, "Not run.")
		}
		a.talk.calm(at)
		text = strings.TrimSpace(text)
		if text != "" {
			a.talk.add(Message{Role: FromModel, Text: clean(text)})
		}
		return answer(text)
	}
	var offered []About
	for _, t := range append(a.Choices(), more{a}) {
		if about := t.About(); !about.ByHand {
			offered = append(offered, about)
		}
	}
	size := len(a.system()) // what the model reads next to the conversation
	for _, about := range offered {
		size += len(about.Name) + len(about.What) + len(about.Args) + 60
	}
	for range maxSteps {
		a.talk.fit(a.room(100) - size)
		m, err := a.next(limited, Prompt{System: a.system(), Messages: a.talk.messages(), Tools: offered})
		if err != nil {
			if ctx.Err() != nil {
				return "", false, ctx.Err()
			}
			log.Print("model: ", err)
			if errors.Is(err, ErrNoAnswer) && at == 0 && limited.Err() == nil {
				// It has thought until there was no room left. Most of the time, a nudge is enough.
				const remark = "(A remark from the program, not from the person: you used up your room with thinking, and wrote no answer. Answer now, or call a tool, and think only briefly.)"
				at = len(a.talk.turns[len(a.talk.turns)-1].messages) + 1
				a.talk.add(Message{Role: FromModel, Text: "(No answer.)"})
				a.talk.add(Message{Role: FromPerson, Text: remark})
				continue
			}
			if len(ran) == 0 {
				a.talk.drop()
				return "", true, nil
			}
			return end("I can't finish this answer, because the model stopped. This is what I found out or did so far.", nil), false, nil
		}
		m.Role = FromModel
		a.talk.add(m)
		if len(m.Calls) == 0 {
			if at == 0 {
				if remark := a.remark(m.Text, in, ran, hint); remark != "" {
					// One more try. A remark is no word of the person, so it doesn't stay in the conversation.
					first, at = m.Text, len(a.talk.turns[len(a.talk.turns)-1].messages)
					a.talk.add(Message{Role: FromPerson, Text: remark})
					continue
				}
			}
			text := m.Text
			if first != "" && len(ran) == 0 && len(a.empty(first, in, ran)) == 0 {
				text = first // the remark changed nothing, and this one was not written for it
			}
			a.talk.calm(at)
			for _, claim := range a.empty(text, in, ran) {
				text = strings.Replace(text, claim, "", 1)
			}
			if strings.TrimSpace(text) == "" && len(shown) == 0 {
				text = "I haven't done anything."
			}
			a.talk.rewrite(text)
			receipt := ""
			if len(ran) == 0 { // what was for a tool is no remark to keep
				receipt = a.receipt(ctx, &in, a.keep(ctx, &in), nil)
				if IsQuestion(in.Text) {
					receipt += under(recalled)
				}
			}
			return answer(text) + receipt + a.changed(), false, nil
		}

		for i, call := range m.Calls {
			call.By, call.Text, call.At, call.Key = ByModel, in.Text, in.At, in.Key
			same := call.Tool + " " + string(call.Args)
			if call.Key != "" {
				call.Key += ":" + same // so that two calls are two things, also if the message comes again
			}
			if done[same] {
				a.result(call, "You called this already, and what it said is above.")
				continue
			}
			outcome, bad, err := a.find(ctx, call)
			if err != nil {
				return "", false, err
			}
			var unclear Unclear
			if errors.As(bad, &unclear) {
				outcome, bad = Outcome{Text: string(unclear), Unclear: true}, nil
			}
			if bad != nil {
				a.result(call, "This call is wrong: "+bad.Error()+".")
				if wrong++; wrong == maxWrong {
					return end("I could not do that: "+bad.Error()+".", m.Calls[i+1:]), false, nil
				}
				continue
			}
			if outcome.Unclear { // it is a question for the person, and their answer goes on from there
				a.result(call, "The program asked the person: "+outcome.Text)
				question := end("", m.Calls[i+1:])
				return a.talk.end(strings.TrimSpace(question + "\n\n" + outcome.Text)), false, nil
			}
			done[same], ran = true, append(ran, call.Tool)
			if outcome.Saved != 0 {
				last = outcome
			}
			if outcome.Final {
				shown = append(shown, "From /"+call.Tool+":\n"+outcome.Text)
			}
			if tool := a.named(call.Tool); tool.About().Outside {
				a.talk.turns[len(a.talk.turns)-1].outside = true
			}
			if a.result(call, outcome.Text); call.Tool != "more" {
				a.long = outcome.Text
			}
		}
	}
	return end(fmt.Sprintf("I stopped after %d steps without an answer. Try to ask in another way.", maxSteps), nil), false, nil
}

// result is what the model gets to read of a tool. If that is long, it is the first part.
func (a *Agent) result(call Call, text string) {
	if all := parts(text, a.room(20)-100); len(all) > 1 && call.Tool != "more" {
		text = all[0] + fmt.Sprintf("\n(Part 1 of %d. The person sees all of it. Call more for another part, only if you need it.)", len(all))
	}
	a.talk.add(Message{Role: FromTool, Text: clean(text), ID: call.ID})
}

// parts cuts a text at the ends of lines, if there are any.
func parts(text string, most int) (all []string) {
	for len(text) > most {
		part := cut(text, most)
		if i := strings.LastIndexByte(part, '\n'); i > most/2 {
			part = part[:i+1]
		}
		all, text = append(all, part), text[len(part):]
	}
	return append(all, text)
}

// more lets the model read on in what a tool said last. It is there for every tool, so that no tool has to care.
type more struct{ a *Agent }

func (more) About() About {
	return About{Name: "more", What: "Read another part of a long text that a tool returned last.", Does: Looks,
		Args: json.RawMessage(`{"type":"object","properties":{"part":{"type":"integer","description":"The number of the part"}},"required":["part"]}`)}
}

func (m more) part(c Call) (string, int, int) {
	var args struct{ Part int }
	json.Unmarshal(c.Args, &args)
	all := parts(m.a.long, m.a.room(20)-100)
	if args.Part < 1 || args.Part > len(all) {
		return "", args.Part, len(all)
	}
	return all[args.Part-1], args.Part, len(all)
}

func (m more) Check(_ context.Context, c Call) (string, error) {
	if text, part, all := m.part(c); text == "" {
		return "", fmt.Errorf("there is no part %d of %d", part, all)
	}
	return "Read on", nil
}

func (m more) Run(_ context.Context, c Call) (Outcome, error) {
	text, part, all := m.part(c)
	return Outcome{Text: fmt.Sprintf("%s\n(Part %d of %d.)", text, part, all)}, nil
}

// named finds a tool that a model may call. It is nil if there is none.
func (a *Agent) named(name string) Tool {
	for _, tool := range append(a.Choices(), more{a}) {
		if about := tool.About(); about.Name == name && !about.ByHand {
			return tool
		}
	}
	return nil
}

// find looks up the tool of a call that the model made, and uses it.
func (a *Agent) find(ctx context.Context, call Call) (Outcome, error, error) {
	tool := a.named(call.Tool)
	if tool == nil {
		return Outcome{}, fmt.Errorf("there is no tool %q", call.Tool), nil
	}
	if err := fits(tool.About().Args, call.Args); err != nil {
		return Outcome{}, err, nil
	}
	if text := argument(call.Args, "text"); text != "" {
		call.Text = text
	}
	return a.use(ctx, tool, call)
}

// look asks the Picker which tool looks right, and weighs the message.
func (a *Agent) look(ctx context.Context, in *Input) Tool {
	if a.Pick == nil {
		return nil
	}
	tool, _, err := a.Pick.Pick(ctx, in.Text, a.Choices())
	if err == nil {
		in.like, err = a.Pick.Weigh(ctx, in.Text, a.Choices())
	}
	if err != nil {
		log.Print("no second opinion: ", err)
		return nil
	}
	if tool == nil || tool.About().ByHand || tool.About().Keeps && a.Keep {
		return nil
	}
	return tool
}

// remark is what the program says to an answer that can't stand like this. It goes by what ran, and by the tools:
// an answer that claims something no tool did, or one without a look although a tool looks right for the message.
func (a *Agent) remark(text string, in Input, ran []string, hint Tool) string {
	if claims := a.empty(text, in, ran); len(claims) > 0 {
		return "(A remark from the program, not from the person: you wrote \"" + strings.TrimSpace(claims[0]) + "\", but no tool did that. Call the tool now, or answer without it.)"
	}
	if hint != nil && len(ran) == 0 {
		return "(A remark from the program, not from the person: you answered without a look. The tool \"" + hint.About().Name + "\" may be right for this. If a tool helps, call it now.)"
	}
	return ""
}

// empty returns the sentences that claim what no tool did.
func (a *Agent) empty(text string, in Input, ran []string) (all []string) {
	for _, sentence := range sentences.FindAllString(text, -1) {
		if slices.ContainsFunc(a.Tools, func(t Tool) bool {
			about := t.About()
			kept := about.Keeps && a.Keep && in.tells() && len(ran) == 0 // the program does that right after
			return !kept && !slices.Contains(ran, about.Name) && claims(sentence, about.Verbs)
		}) {
			all = append(all, sentence)
		}
	}
	return all
}
