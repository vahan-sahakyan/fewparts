package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestFakeTalks(t *testing.T) { coretest.Talks(t, &coretest.FakeTalks{}) }

func in(t *testing.T, a *Agent, talk, text string) string {
	t.Helper()
	reply, err := a.Reply(t.Context(), Input{Text: text, At: time.Now(), Talk: talk})
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// Conversations share the memory and the tools, and nothing else.
func TestConversationsApart(t *testing.T) {
	for name, talks := range map[string]Talks{"in this program only": nil, "kept": &coretest.FakeTalks{}} {
		t.Run(name, func(t *testing.T) {
			wipe := &tool{final: true, about: About{Name: "wipe", What: "Wipe.", Starts: []string{"wipe"}}, says: Outcome{Text: "Wiped.", Final: true}}
			var saw string
			a := &Agent{Memory: &coretest.FakeMemory{}, Talks: talks, Tools: []Tool{wipe}, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
				saw = chat(p)
				return text("Yes, I did it."), nil
			})}
			in(t, a, "a", "the lamp is blue")
			in(t, a, "b", "the fern is green")
			if in(t, a, "a", "tell me more"); strings.Contains(saw, "fern") || !strings.Contains(saw, "lamp") {
				t.Errorf("in a, the model saw\n%s", saw)
			}
			in(t, a, "a", "wipe the table")
			if got := in(t, a, "b", "yes"); strings.Contains(got, "Wiped") {
				t.Errorf("a yes in b answered the question in a: %q", got)
			}
			if got := in(t, a, "b", "/yes"); !strings.Contains(got, "not waiting") {
				t.Errorf("/yes in b: got %q", got)
			}
			if got := in(t, a, "a", "yes"); got != "Wiped." {
				t.Errorf("a yes in a: got %q", got)
			}
			if got := in(t, a, "b", "did you do it?"); strings.Contains(got, "Wiped") {
				t.Errorf("b knows what was done in a: %q", got)
			}
			if got := in(t, a, "a", "did you do it?"); !strings.Contains(got, "Yes") && !strings.Contains(got, "Wiped.") {
				t.Errorf("a doesn't know what was done: %q", got)
			}
			in(t, a, "a", "/new")
			if in(t, a, "a", "hello"); saw != "I: hello" {
				t.Errorf("after /new in a, the model saw\n%s", saw)
			}
			if in(t, a, "b", "hello"); !strings.Contains(saw, "fern") {
				t.Errorf("after /new in a, b is\n%s", saw)
			}
		})
	}
}

// What the program keeps by itself belongs to its conversation. What a strong model found worth keeping is for all of them.
func TestSaidInOne(t *testing.T) {
	kept := &tool{final: true, about: About{Name: "keep", What: "Keep.", Does: Adds, Keeps: true, Offer: "Keep it?",
		Args: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)}}
	for _, drives := range []bool{false, true} {
		memory := &coretest.FakeMemory{}
		memory.Save(t.Context(), Item{Kind: Note, Text: "The pump is in the shed"})
		memory.Save(t.Context(), Item{Kind: Said, Text: "the hose is new"}) // from before there were several conversations
		keep := fitting{whole{saves{kept, memory}}}
		var saw string
		var next []Message
		a := &Agent{Memory: memory, Keep: true, Drives: drives, Tools: []Tool{keep}, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
			saw = chat(p)
			if len(next) > 0 {
				m := next[0]
				next = next[1:]
				return m, nil
			}
			return text("Fine."), nil
		})}
		if drives {
			next = []Message{calls("keep", "{}")}
		}
		in(t, a, "a", "I want to grow tomatoes")
		for talk, has := range map[string]bool{"a": true, "b": drives, "": drives} {
			in(t, a, talk, "/new") // or it is in front of the model anyway
			if got := in(t, a, talk, "what about the tomatoes, the pump and the hose?"); strings.Contains(saw+got, "want to grow tomatoes") != has ||
				!strings.Contains(saw, "in the shed") || !strings.Contains(saw, "hose is new") {
				t.Errorf("drives %v, in %q: the answer is %q, the model saw\n%s", drives, talk, got, saw)
			}
		}
		if !drives {
			continue
		}
		next = []Message{calls("keep", "{}")}
		if got := in(t, a, "a", "put this down for me: the plumber comes on the 12th"); !strings.Contains(got, "Kept as") {
			t.Errorf("got %q", got)
		}
		in(t, a, "a", "the gate is green") // the model doesn't find that worth it
		if in(t, a, "a", "which color has the gate?"); !strings.Contains(saw, "is green") {
			t.Errorf("a doesn't have what was said in it: %s", saw)
		}
		if in(t, a, "b", "which color has the gate, and when does the plumber come?"); strings.Contains(saw, "is green") || !strings.Contains(saw, "comes on the 12th") {
			t.Errorf("b has to know what was kept, and nothing else from a: %s", saw)
		}
		if all, _ := memory.List(t.Context(), Said); len(all) != 3 {
			t.Errorf("it is there twice: %v", all)
		}
	}
}

type fitting struct{ whole }

func (fitting) Fits(text string) bool { return !IsQuestion(text) }

var clock = regexp.MustCompile(`It is [A-Z][^)]*`)

// A program that is restarted after every message gives the model exactly the same to read as one that runs on
// and keeps nothing.
func TestSurvivesRestart(t *testing.T) {
	for _, drives := range []bool{false, true} {
		run := func(restart bool) (all []string) {
			var a *Agent
			var talks Talks // without it, everything stays in the program
			memory := &coretest.FakeMemory{}
			if restart {
				talks = &coretest.FakeTalks{}
			}
			start := func() {
				look := &tool{final: true, about: About{Name: "look", What: "Look.", Does: Looks, Starts: []string{"look"}, Outside: true, Args: json.RawMessage(`{"type":"object"}`)},
					says: Outcome{Text: strings.Repeat("It is <|fine|> \"here\". ", 60), Final: true}}
				a = &Agent{Memory: memory, Talks: talks, Keep: true, Drives: drives, Room: 5000, Tools: []Tool{look}}
				a.Model = coretest.FakeModel(func(p Prompt) (Message, error) {
					b, _ := json.Marshal(p.Messages)
					all = append(all, string(b))
					last := p.Messages[len(p.Messages)-1]
					if drives && last.Role == FromPerson && strings.Contains(last.Text, "read on") {
						return Message{Role: FromModel, Calls: []Call{{ID: "more", Tool: "more", Args: json.RawMessage(`{"part":2}`)}}}, nil
					}
					if drives && last.Role == FromPerson && strings.Contains(last.Text, "look") {
						return Message{Role: FromModel, Text: "A moment.", Calls: []Call{{ID: fmt.Sprint("call-", len(all)), Tool: "look", Args: json.RawMessage(`{ "a":1}`)}}}, nil
					}
					return text(fmt.Sprintf("Answer %d. And some more of it.", len(all))), nil
				})
			}
			start()
			for i, s := range []string{"my bike is in the cellar", "look at it", "where is my bike?", "thanks", "look again, please", "read on", "did you do it?", "TOLD", "and what now?", "where is it?",
				strings.Repeat("long ", 300), strings.Repeat("longer ", 200), "where is my bike?", strings.Repeat("and on ", 200), "fine", "TOLD", "TOLD", "where is my bike?", "bye"} {
				if restart {
					start()
				}
				if s == "TOLD" {
					a.Told("x", fmt.Sprint("Reminder: number ", i))
				} else {
					all = append(all, "answer: "+in(t, a, "x", s))
				}
			}
			return all
		}
		once, often := run(false), run(true)
		for i := range min(len(once), len(often)) {
			if clock.ReplaceAllString(once[i], "") != clock.ReplaceAllString(often[i], "") {
				t.Fatalf("drives %v, step %d: it ran on with\n%s\nand after a restart it is\n%s", drives, i, once[i], often[i])
			}
		}
		if len(once) != len(often) || len(once) < 25 {
			t.Errorf("%d and %d steps", len(once), len(often))
		}
	}
}

// A yes after a restart gets no invented answer, because nobody knows any more what it is for.
func TestYesAfterRestart(t *testing.T) {
	talks := &coretest.FakeTalks{}
	wipe := &tool{final: true, about: About{Name: "wipe", What: "Wipe.", Starts: []string{"wipe"}}, says: Outcome{Text: "Wiped.", Final: true}}
	start := func() *Agent {
		return &Agent{Memory: &coretest.FakeMemory{}, Talks: talks, Tools: []Tool{wipe}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text("Good."), nil })}
	}
	a := start()
	in(t, a, "x", "hello")
	in(t, a, "x", "wipe the table")
	a.Told("x", "Reminder: tea")
	if got := in(t, start(), "x", "yes"); !strings.Contains(got, "not waiting for a yes") {
		t.Errorf("got %q", got)
	}
	if got := in(t, start(), "x", "yes"); got != "Good." { // the question is settled
		t.Errorf("then got %q", got)
	}
}

// What was forgotten is in no conversation any more, also not in what is out of the model's view.
func TestForgetReachesTalks(t *testing.T) {
	talks, memory := &coretest.FakeTalks{}, &coretest.FakeMemory{}
	forget := &tool{final: true, about: About{Name: "forget", What: "Forget."}}
	var a, other *Agent
	during := func() {}
	model := coretest.FakeModel(func(Prompt) (Message, error) { during(); return text("Kept in mind."), nil })
	start := func() *Agent {
		return &Agent{Memory: memory, Talks: talks, Keep: true, Room: 1500, Model: model, Tools: []Tool{removesAll{forget, memory, talks}}}
	}
	a, other = start(), start()
	memory.Save(t.Context(), Item{Kind: Said, Text: "the safe code is on the red note"}) // 1, for every conversation
	in(t, a, "x", "the safe code is on the red note")
	in(t, a, "x", "I like green tea")
	for range 12 { // until the first ones are out of view
		in(t, a, "x", strings.Repeat("filler ", 12)+"?")
	}
	in(t, a, "y", "how are you?")
	in(t, other, "z", "where is the safe code?")
	in(t, a, "y", "the fern needs water")
	there := func(text string) (ids []string) {
		all, _ := talks.Talks(t.Context())
		for _, id := range all {
			if state, _ := talks.Talk(t.Context(), id); strings.Contains(string(state), text) {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return ids
	}
	if got := there("safe code"); !slices.Equal(got, []string{"x", "z"}) {
		t.Fatalf("it is in %q", got)
	}

	// The other program is in the middle of an answer that has the words, while this one forgets them.
	during = func() {
		during = func() {}
		if got := in(t, a, "y", "/forget 1"); !strings.HasPrefix(got, "Gone") {
			t.Errorf("got %q", got)
		}
	}
	in(t, other, "z", "is the safe code still on the red note?")
	if got := there("safe code"); len(got) != 0 {
		state, _ := talks.Talk(t.Context(), got[0])
		t.Errorf("after /forget it is still in %q: %s", got, state)
	}
	if !slices.Equal(there("the fern needs water"), []string{"y"}) {
		t.Errorf("the fern is in %q", there("the fern needs water"))
	}
	if in(t, a, "y", "and now?"); len(there("and now?")) != 1 {
		t.Error("the conversation in which it was forgotten doesn't go on")
	}
}

type removesAll struct {
	*tool
	memory Memory
	talks  Talks
}

func (r removesAll) Run(ctx context.Context, c Call) (Outcome, error) {
	var i Item
	fmt.Sscan(c.Text, &i.ID)
	all, _ := r.memory.List(ctx, Said)
	i.Text = all[slices.IndexFunc(all, func(one Item) bool { return one.ID == i.ID })].Text
	if _, err := Forget(ctx, r.talks, i); err != nil {
		return Outcome{}, err
	}
	return Outcome{Text: "Gone.", Final: true, Gone: i}, r.memory.Delete(ctx, i.ID)
}

// What is out of view for a small model comes back for one with more room, and the person hears once that it is out.
func TestOutOfView(t *testing.T) {
	var saw string
	traits := Traits{Name: "small", Room: 1500}
	a := &Agent{Memory: &coretest.FakeMemory{}, Talks: &coretest.FakeTalks{}}
	a.Model = turns{&traits, coretest.FakeModel(func(p Prompt) (Message, error) { saw = chat(p); return text("I see."), nil })}
	in(t, a, "x", "the first thing is a violin")
	told := 0
	for i := range 30 {
		if strings.Contains(in(t, a, "x", fmt.Sprintf("number %d %s", i, strings.Repeat("x", 60))), "I don't see its beginning") {
			told++
		}
	}
	if told != 1 || strings.Contains(saw, "violin") {
		t.Errorf("told %d times, and the model saw\n%s", told, saw)
	}
	traits = Traits{Name: "big", Room: 20000}
	if in(t, a, "x", "go on"); !strings.Contains(saw, "violin") || !strings.Contains(saw, "number 29") {
		t.Errorf("the big model saw\n%s", saw)
	}
}

type turns struct {
	traits *Traits
	Model
}

func (s turns) Now(context.Context) (Model, Traits) { return s.Model, *s.traits }
func (s turns) Lines(context.Context) []string      { return nil }

// A state that nobody can read, or that can't be saved, costs no answer.
func TestTalksTrouble(t *testing.T) {
	talks := &coretest.FakeTalks{}
	talks.SaveTalk(t.Context(), "x", nil, []byte("not JSON"))
	a := &Agent{Memory: &coretest.FakeMemory{}, Talks: talks, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text("Hello."), nil })}
	if got := in(t, a, "x", "hi there"); got != "Hello." {
		t.Errorf("got %q", got)
	}
	if state, _ := talks.Talk(t.Context(), "x"); !json.Valid(state) {
		t.Errorf("it is still %q", state)
	}
	a.Talks = fullTalks{talks}
	if got := in(t, a, "x", "hi there"); got != "Hello." {
		t.Errorf("got %q", got)
	}
}

type fullTalks struct{ *coretest.FakeTalks }

func (fullTalks) SaveTalk(context.Context, string, []byte, []byte) error {
	return errors.New("the disk is full")
}

// What a tool showed the person is a source for another tool after the model has lost it from view, and after a restart.
// The words of the model are none, another conversation has none of it, and what was forgotten is gone from there too.
func TestShown(t *testing.T) {
	talks := &coretest.FakeTalks{}
	memory := &coretest.FakeMemory{}
	memory.Save(t.Context(), Item{Kind: Said, Text: "the lamp for sale"}) // 1
	args := json.RawMessage(`{"type":"object"}`)
	look := &tool{about: About{Name: "look", What: "Look.", Does: Looks, Args: args}, says: Outcome{Text: "The lamp for sale: 13 200 $\n" + strings.Repeat("page ", 300) + "77", Brief: "The lamp for sale: 13 200 $", Final: true}}
	show := &tool{about: About{Name: "show", What: "Show.", Does: Looks, Args: args}, says: Outcome{Text: "Shown 99.", Final: true}}
	sees := func(id string) (all string) {
		a := &Agent{Memory: memory, Talks: talks, Drives: true, Room: 5000, Tools: []Tool{look, show}}
		a.Model = coretest.FakeModel(func(p Prompt) (Message, error) {
			last := p.Messages[len(p.Messages)-1]
			for _, name := range []string{"look", "show"} {
				if last.Role == FromPerson && strings.Contains(last.Text, name+" it") {
					return calls(name, "{}"), nil
				}
			}
			return text("I think it costs 555."), nil
		})
		if id == "x" {
			in(t, a, id, "look it up")
			for range 25 {
				in(t, a, id, strings.Repeat("filler ", 60)+"?")
			}
		}
		in(t, a, id, "show it")
		for _, s := range show.calls[len(show.calls)-1].Seen {
			all += s.Tool + ": " + s.Text + "\n"
		}
		return all
	}
	got := sees("x")
	if !strings.Contains(got, "look: The lamp for sale: 13 200 $\n") || strings.Contains(got, "77") || strings.Contains(got, "555") || strings.Contains(got, "99") {
		t.Errorf("got %q", got)
	}
	if got := sees("y"); strings.Contains(got, "13 200") {
		t.Errorf("another conversation has %q", got)
	}
	if gone, err := Forget(t.Context(), talks, Item{ID: 1, Kind: Said, Text: "the lamp for sale"}); gone == 0 || err != nil {
		t.Errorf("forgot %d, %v", gone, err)
	}
	if state, _ := talks.Talk(t.Context(), "x"); strings.Contains(string(state), "13 200") {
		t.Errorf("it is still in %s", state)
	}
}

// Too much is cut between two lines, never in a number.
func TestShownLong(t *testing.T) {
	for text, want := range map[string]int{strings.Repeat("a 15 500\n", 500): 2042, strings.Repeat("15 500 ", 500): 0, strings.Repeat("x", 2048): 2048} {
		args := json.RawMessage(`{"type":"object"}`)
		look := &tool{about: About{Name: "look", What: "Look.", Does: Looks, Args: args}, says: Outcome{Text: "x", Brief: text, Final: true}}
		show := &tool{about: About{Name: "show", What: "Show.", Does: Looks, Args: args}, says: Outcome{Text: "Shown."}}
		var saw Prompt
		in(t, &Agent{Memory: &coretest.FakeMemory{}, Drives: true, Tools: []Tool{look, show}, Model: driver(t, &saw, calls("look", "{}"), calls("show", "{}"), Message{Role: FromModel, Text: "Done."})}, "x", "go")
		got := 0
		for _, s := range show.calls[0].Seen {
			if s.Tool == "look" && !strings.Contains(s.Text, "(From the program") { // which is the result itself
				got += len(s.Text)
			}
		}
		if got != want {
			t.Errorf("kept %d of %.20q, want %d", got, text, want)
		}
	}
}
