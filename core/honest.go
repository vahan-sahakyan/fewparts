package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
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
	denial    = regexp.MustCompile(`(?:^|[^\pL'])i (?:did not|didn't|have not|haven't|never)(?:$|[^\pL'])`)
	// These words turn a claim into something else: "I can't save", "I could save", "I'm here to save".
	notDone = []string{"not", "never", "cannot", "can", "can't", "could", "couldn't", "would", "might", "may", "must", "should",
		"don't", "didn't", "won't", "haven't", "wouldn't", "to", "if", "do", "did", "you", "your", "without"}
)

// denies says whether a sentence tells of something that the model didn't do: "I didn't do anything."
func denies(sentence string) bool {
	return denial.MatchString(strings.ToLower(strings.ReplaceAll(sentence, "’", "'")))
}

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

// ran notes how a tool or the program begins what it says, like "Saved as ". From then on nobody else gets to.
func (a *Agent) ran(text string) {
	line, _, _ := strings.Cut(text, "\n")
	if i := strings.IndexFunc(line, func(r rune) bool { return r == ':' || unicode.IsDigit(r) }); i > 0 {
		line = line[:i]
	}
	if len(line) > 5 && !slices.Contains(a.begins, line) {
		a.begins = append(a.begins[max(0, len(a.begins)-50):], line)
	}
}

func (a *Agent) copied(sentence string) bool {
	return slices.ContainsFunc(a.begins, func(b string) bool { return strings.HasPrefix(strings.TrimSpace(sentence), b) })
}

// bringsUp says whether an answer talks about a tool that the person never mentioned: "The reminder is noted."
// Nobody asked for one, and none ran, so there is nothing true to say about it. Asking for more is fine.
func bringsUp(sentence, tool, message string) bool {
	mentions := func(text string) bool {
		return slices.ContainsFunc(Words(text), func(w string) bool { return strings.HasPrefix(w, tool) })
	}
	return !IsQuestion(sentence) && !IsQuestion(message) && mentions(sentence) && !mentions(message)
}

// honest takes out of an answer what the model claims to have done, and offers to really do it.
// It is only for answers without a tool. Small talk like "thank you" is nothing to do anything with, so
// there it offers nothing, and if something was done just before, the claim is about that. "Did you do it?" gets
// what was really done last, in place of a claim, and of a "No, I didn't" too. A claim about saving is true if the message was kept, and else the receipt offers it.
func (a *Agent) honest(answer string, in Input, recalled bool, refused Tool) string {
	few := in.like.Small || len(Words(in.Text)) < 2
	bare := few && !IsQuestion(in.Text)
	latest, ago := a.talk.last()
	done := bare && ago == 1
	var left strings.Builder
	var offered Tool
	claimed := false
	for _, sentence := range sentences.FindAllString(answer, -1) {
		tool, more := Tool(nil), claims(sentence, acts)
		bad := more || few && !bare && latest != "" && denies(sentence)
		if done && !a.copied(sentence) {
			left.WriteString(sentence)
			continue
		}
		for _, t := range a.Tools {
			about := t.About()
			verbs := about.Verbs
			if IsQuestion(in.Text) || recalled { // then the model may really remember something
				verbs = slices.DeleteFunc(slices.Clone(verbs), func(v string) bool { return v == "remember" })
			}
			if claims(sentence, verbs) {
				tool, bad = t, true
			} else if !about.Keeps && len(verbs) > 0 && bringsUp(sentence, about.Name, in.Text) {
				bad, more = true, true
				if _, ok := t.(Fitter); ok && tool == nil { // it can tell if the message may be for it after all
					tool = t
				}
			}
		}
		if tool != nil && tool.About().Keeps {
			bad = more || in.kept == 0
			if in.tells() {
				tool = nil
			}
		}
		if a.copied(sentence) {
			tool, bad = nil, true
		}
		if !bad {
			left.WriteString(sentence)
			continue
		}
		claimed = true
		if tool != nil && !bare && Offers(tool, in.Text) && (refused == nil || refused.About().Name != tool.About().Name) {
			offered = tool
		}
	}
	if !claimed {
		return answer
	}
	text := strings.TrimSpace(left.String())
	switch {
	case few && !bare && latest != "":
		text = "The last thing I did:\n" + latest // the rest of the answer goes with the wrong claim
	case offered != nil:
		// One question is enough, and a yes is for this one.
		text = strings.TrimSpace(strings.Join(slices.DeleteFunc(sentences.FindAllString(text, -1), IsQuestion), ""))
		text += "\n\nI haven't done anything yet. " + a.guess(offered, in)
	case text == "" && refused != nil:
		text = "All right, I left it."
	case text == "" && in.tells():
		text = "I see."
	case text == "" && in.like.Small:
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
