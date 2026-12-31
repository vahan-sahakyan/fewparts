package core

import (
	"regexp"
	"slices"
	"strings"
)

// A small model says "I've noted that" when nothing was noted, also if its rules forbid it.
// So the harness reads what the model wrote, and it knows whether a tool ran. A sentence that claims an
// act that didn't happen goes, and if there is a tool for the act, the person gets asked about it.
//
// This goes by words, in English. They are the model's words and not the person's, there are few ways
// to claim something, and a comparison of meanings can't tell "I saved it" from "I can save it".

// acts are what no tool of the harness is behind.
var acts = []string{"check", "checked", "checking", "search", "searched", "looked up", "send", "sent", "booked", "ordered",
	"delete", "deleted", "update", "updated", "done", "turned on", "turned off", "switched on", "switched off", "monitor", "monitoring"}

var (
	sentences = regexp.MustCompile(`(?s).+?(?:[.!?…]+["”»)]*(?:\s+|$)|\n+|$)`)
	mine      = regexp.MustCompile(`(?:^|[^\pL'])(?:i|i've|i'll|i'm|let me) `)
	inWord    = regexp.MustCompile(`^[\pL']`)
	// These words turn a claim into something else: "I can't save", "I could save", "I'm here to save".
	notDone = []string{"not", "never", "cannot", "can", "can't", "could", "couldn't", "would", "might", "may", "must", "should",
		"don't", "didn't", "won't", "haven't", "wouldn't", "to", "if", "do", "did", "you", "your", "without"}
)

// claims says whether a sentence claims that one of these things was done, or is being done.
func claims(sentence string, verbs []string) bool {
	s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(sentence), "’", "'"))
	if strings.HasSuffix(strings.TrimRight(s, "\"”)"), "?") {
		return false
	}
	has := func(rest, verb string) bool {
		after, ok := strings.CutPrefix(rest, verb)
		return ok && (after == "" || !inWord.MatchString(after))
	}
	for _, verb := range verbs {
		done := strings.HasSuffix(verb, "ed") || verb == "set" || verb == "sent" || verb == "done"
		if has(s, verb) && done && len(strings.Fields(s)) <= 3 { // "Noted!"
			return true
		}
		for _, subject := range []string{"it's ", "it is ", "that's ", "that is ", "all ", "it has been ", "reminder is ", "alarm is ", "timer is ", "note is "} { // "It's saved."
			for _, soft := range []string{"", "now ", "already ", "all "} {
				if i := strings.Index(s, subject+soft+verb); i >= 0 && done && has(s[i+len(subject+soft):], verb) {
					return true
				}
			}
		}
		for at := 0; at < len(s); {
			m := mine.FindStringIndex(s[at:])
			if m == nil {
				break
			}
			// Up to three words may stand between: "I've just quickly noted".
			rest := s[at+m[1]:]
			for range 4 {
				if has(rest, verb) {
					return true
				}
				word, more, ok := strings.Cut(rest, " ")
				if !ok || slices.Contains(notDone, word) || strings.ContainsAny(word, ",;:") {
					break
				}
				rest = more
			}
			at += m[1]
		}
	}
	return false
}

// honest takes out of an answer what the model claims to have done, and offers to really do it.
// It is only for answers without a tool. Small talk like "thank you" is nothing to do anything with, so
// there it offers nothing. If something was done just before, "thanks" and "did you do it?" are about that,
// and so is the claim.
func (a *Agent) honest(answer string, in Input, kept, recalled bool, refused Tool) string {
	few := in.small || len(Words(in.Text)) < 2
	if n := len(a.talk.turns); few && n > 1 && a.talk.turns[n-2].done {
		return answer
	}
	bare := few && !IsQuestion(in.Text)
	var left strings.Builder
	var offered Tool
	claimed := false
	for _, sentence := range sentences.FindAllString(answer, -1) {
		tool, bad := Tool(nil), claims(sentence, acts)
		for _, t := range a.Tools {
			about := t.About()
			verbs := about.Verbs
			if IsQuestion(in.Text) || recalled { // then the model may really remember something
				verbs = slices.DeleteFunc(slices.Clone(verbs), func(v string) bool { return v == "remember" })
			}
			if claims(sentence, verbs) {
				tool, bad = t, true
			}
		}
		if tool != nil && kept && slices.Contains(tool.About().Verbs, "remember") {
			tool, bad = nil, false // it is true: see Agent.Keep
		}
		if !bad {
			left.WriteString(sentence)
			continue
		}
		claimed = true
		if tool != nil && !bare && tool.About().Offer != "" && (refused == nil || refused.About().Name != tool.About().Name) {
			if f, ok := tool.(Fitter); !ok || f.Fits(in.Text) {
				offered = tool
			}
		}
	}
	if !claimed {
		return answer
	}
	text := strings.TrimSpace(left.String())
	switch {
	case offered != nil:
		// One question is enough, and a yes is for this one.
		text = strings.TrimSpace(strings.Join(slices.DeleteFunc(sentences.FindAllString(text, -1), IsQuestion), ""))
		text += "\n\nI haven't done anything yet. " + a.guess(offered, in)
	case text == "" && refused != nil:
		text = "All right, I left it."
	case text == "" && in.small:
		text = "All right."
	case text == "":
		text = "I can't do that. /help shows what I can do."
	}
	text = strings.TrimSpace(text)
	// The conversation gets the corrected answer, or the model would believe itself.
	last := &a.talk.turns[len(a.talk.turns)-1]
	last.messages[len(last.messages)-1].Text = text
	if a.offer != nil && a.offer.last && a.offer.in != nil {
		a.offer.done = true
	}
	return text
}
