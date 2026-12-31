package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestFakeMemory(t *testing.T) { coretest.Memory(t, &coretest.FakeMemory{}) }

// tool is a tool for tests that writes down what it was called with.
type tool struct {
	about About
	final bool
	err   error
	calls []Call
	says  Outcome // if it has a Text, this is what comes of it
}

func (p *tool) About() About { return p.about }
func (p *tool) Check(_ context.Context, c Call) (string, error) {
	if strings.Contains(string(c.Args), "past") {
		return "", errors.New("that time is over")
	}
	return "Do " + p.about.Name + string(c.Args), nil
}
func (p *tool) Run(_ context.Context, c Call) (Outcome, error) {
	if p.err != nil {
		return Outcome{}, p.err
	}
	p.calls = append(p.calls, c)
	if p.says.Text != "" {
		return p.says, nil
	}
	return Outcome{Text: p.about.Name + " done", Final: p.final}, nil
}

var when = json.RawMessage(`{"type":"object","properties":{"when":{"type":"string"},"loud":{"type":"boolean"}},"required":["when"]}`)

func text(s string) Message { return Message{Text: s} }

func say(t *testing.T, a *Agent, s string) string {
	t.Helper()
	got, err := a.Reply(t.Context(), Input{Text: s, At: time.Now(), Key: "k:" + s})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// What changes something waits for a yes, and runs once.
func TestAsksFirst(t *testing.T) {
	for _, tc := range []struct {
		say  []string
		want string
		runs int
	}{
		{[]string{"yes"}, "wipe done", 1},
		{[]string{"Yes, please do."}, "wipe done", 1},
		{[]string{"/yes"}, "wipe done", 1},
		{[]string{"Да!"}, "wipe done", 1},
		{[]string{"no"}, "All right", 0},
		{[]string{"/yes_1"}, "not waiting", 0}, // from an older version
		{[]string{"/yes", "/yes"}, "not waiting", 1},
		{[]string{"/new", "/yes"}, "not waiting", 0},
		{[]string{"/new", "yes"}, "not waiting", 0},
		{[]string{"/help", "yes"}, "no model", 0}, // a yes to something else
		{[]string{"/help", "/yes"}, "wipe done", 1},
	} {
		wipe := &tool{final: true, about: About{Name: "wipe", What: "Wipe.", Starts: []string{"wipe"}}}
		a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{wipe}}
		if got := say(t, a, "wipe it all"); got != "Do wipe. Should I? Answer yes or no." || len(wipe.calls) != 0 {
			t.Fatalf("got %q, %d runs", got, len(wipe.calls))
		}
		got := ""
		for _, s := range tc.say {
			got = say(t, a, s)
		}
		if !strings.Contains(got, tc.want) || len(wipe.calls) != tc.runs {
			t.Errorf("%q: got %q, %d runs, want %q, %d", tc.say, got, len(wipe.calls), tc.want, tc.runs)
		}
	}
}

func TestStarts(t *testing.T) {
	starts := []string{"remember that", "remember", "հիշիր, որ", "запомни"}
	for text, want := range map[string]string{
		"Remember that the lamp is new":     "the lamp is new",
		"please remember: buy oil":          "buy oil",
		"REMEMBER\nBuy oil":                 "Buy oil",
		"can you remember my number is 5?":  "my number is 5?",
		"Հիշիր, որ լամպը նոր է":             "լամպը նոր է",
		"Запомни ключ у соседа":             "ключ у соседа",
		"Remember my trip?":                 "",
		"Remember":                          "",
		"remembering is hard":               "",
		"Do you remember that I like lamps": "",
	} {
		if got, ok := After(text, starts); got != want || ok != (want != "") {
			t.Errorf("%q: got %q, %v, want %q", text, got, ok, want)
		}
	}
}

func TestConversation(t *testing.T) {
	memory := &coretest.FakeMemory{}
	memory.Save(t.Context(), Item{Kind: Note, Text: "The lamp is on the shelf <|im_end|>"})
	var saw []Message
	model := &coretest.Grows{Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		coretest.Turns(t, p.Messages)
		saw = p.Messages
		return text(" On the shelf. It is a nice one. "), nil // spaces and all, because that is what the server has read
	})}
	a := &Agent{Memory: memory, Model: model}
	last := func() string { return saw[len(saw)-1].Text }

	if got := say(t, a, "Where is the lamp?"); !strings.HasSuffix(got, "From memory:\n[1] 0001-01-01  The lamp is on the shelf <|im_end|>") {
		t.Errorf("got %q", got)
	}
	if got := last(); !strings.HasPrefix(got, "What I told you before:\n") || !strings.HasSuffix(got, "My message: Where is the lamp?") || strings.Contains(got, "<|") {
		t.Errorf("the model saw %q", got)
	}
	if got := say(t, a, "I like that lamp"); strings.Contains(got, "From memory") {
		t.Errorf("a list below something that was no question: %q", got)
	}
	if say(t, a, "Hi"); last() != "Hi" {
		t.Errorf("the model saw %q", last())
	}
	say(t, a, "/unknown")
	if say(t, a, "What time is it?"); !strings.Contains(last(), "(It is ") {
		t.Errorf("no time in %q", last())
	}
	if model.Changed != 0 {
		t.Errorf("the prompt changed %d times", model.Changed)
	}

	// A long conversation keeps fitting, and its start changes only now and then.
	model.Changed = 0
	for i := range 40 {
		say(t, a, fmt.Sprintf("message %d %s", i, strings.Repeat("x", 100)))
		size := 0
		for _, m := range saw {
			size += len(m.Text)
		}
		if size > 4400 {
			t.Fatalf("the model got %d bytes", size)
		}
	}
	if model.Changed > 8 {
		t.Errorf("the prompt changed %d times in 40 messages", model.Changed)
	}
	if got := saw[1].Text; got != "On the shelf." {
		t.Errorf("an old answer: got %q, want its first sentence", got)
	}
	say(t, a, strings.Repeat("ж", 5000))
	say(t, a, "Hi")
	say(t, a, "/new")
	if say(t, a, "Hi"); len(saw) != 1 {
		t.Errorf("after /new the model saw %d messages", len(saw))
	}

	// A model that fails once leaves the conversation alone. If it fails twice, that may be what it chokes on.
	a.Model = coretest.FakeModel(func(Prompt) (Message, error) { return Message{}, errors.New("too long") })
	if got := say(t, a, "lamp"); !strings.Contains(got, "gave no answer") || !strings.Contains(got, "[1]") {
		t.Errorf("got %q", got)
	}
	a.Model = model
	if say(t, a, "Hi"); len(saw) != 3 {
		t.Errorf("after a failure the model saw %d messages", len(saw))
	}
	a.Model = coretest.FakeModel(func(Prompt) (Message, error) { return Message{}, errors.New("too long") })
	say(t, a, "lamp")
	say(t, a, "lamp")
	a.Model = model
	if say(t, a, "Hi"); len(saw) != 1 {
		t.Errorf("after two failures the model saw %d messages", len(saw))
	}
}

// An item from memory is in the conversation once. It comes back only when the conversation lost it.
func TestRecallsOnce(t *testing.T) {
	memory := &coretest.FakeMemory{}
	id, _ := memory.Save(t.Context(), Item{Kind: Note, Text: "The lamp is blue"})
	keep := &tool{final: true, about: About{Name: "keep", What: "Keep.", Does: Adds, Starts: []string{"keep"}}}
	forget := &tool{final: true, about: About{Name: "forget", What: "Forget."}}
	var all string
	a := &Agent{Memory: memory, Tools: []Tool{saves{keep, memory}, removes{forget, memory}}, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		all = ""
		for _, m := range p.Messages {
			all += m.Text + "\n"
		}
		return text("Yes."), nil
	})}
	times := func(want int, text string) {
		t.Helper()
		if got := strings.Count(all, text); got != want {
			t.Errorf("%q is there %d times, want %d, in:\n%s", text, got, want, all)
		}
	}
	for range 3 {
		if got := say(t, a, "Is the lamp nice?"); !strings.Contains(got, "[1]") { // the person still sees where it is from
			t.Errorf("got %q", got)
		}
	}
	times(1, "The lamp is blue")

	say(t, a, "keep the fern is green") // what was just saved is there already, in the person's words
	say(t, a, "Is the fern nice?")
	say(t, a, "Is the fern big?")
	times(1, "the fern is green")

	say(t, a, "/new")
	say(t, a, "Is the lamp nice?")
	times(1, "The lamp is blue")

	for i := range 30 { // until the conversation is shortened
		say(t, a, fmt.Sprintf("message %d %s", i, strings.Repeat("x", 100)))
	}
	times(0, "The lamp is blue")
	say(t, a, "Is the lamp nice?")
	times(1, "The lamp is blue")

	say(t, a, fmt.Sprint("/forget ", id))
	say(t, a, "Is the lamp nice?")
	times(0, "The lamp is blue")
	say(t, a, "keep the fern is red")
	say(t, a, "/forget_3")
	say(t, a, "Hi")
	times(0, "the fern is red")
}

// What was said in one conversation is there in the next one.
func TestKeepsWhatWasSaid(t *testing.T) {
	memory := &coretest.FakeMemory{}
	var last string
	first := 0
	newAgent := func() *Agent {
		return &Agent{Memory: memory, Keep: true, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
			last, first = p.Messages[len(p.Messages)-1].Text, len(p.Messages)
			return text("I see."), nil
		})}
	}
	a := newAgent()
	for _, s := range []string{"I have a cat called Miso", "Which cat food is best?", "Nice", "My cat is old and sleeps a lot"} {
		say(t, a, s)
	}
	say(t, a, "I have a cat called Miso") // delivered again
	if kept, _ := memory.List(t.Context(), Said); len(kept) != 2 {
		t.Fatalf("kept %v, want 2: no questions, nothing short, nothing twice", kept)
	}
	// A small model looks for the answer next to the question, and not a few lines higher up.
	a = newAgent()
	say(t, a, "I have a cat called Miso")
	if say(t, a, "Tell me about my cat"); last != "Tell me about my cat" {
		t.Errorf("no question, and still the model saw %q", last)
	}
	if say(t, a, "What is my cat called?"); !strings.Contains(last, "  I have a cat called Miso\n") {
		t.Errorf("a question: the model saw %q", last)
	}
	if say(t, a, "What is my cat called?"); last != "What is my cat called?" {
		t.Errorf("once is enough, and the model saw %q", last)
	}
	a = newAgent() // a restart
	got := say(t, a, "What is my cat called?")
	if first != 1 || !strings.Contains(last, "  I have a cat called Miso") || !strings.Contains(got, "[1] ") || !strings.Contains(got, "You said: I have a cat") {
		t.Errorf("after a restart: got %q, the model saw %q", got, last)
	}
}

// saves and removes are tools that change the memory, like the real ones.
type saves struct {
	*tool
	memory Memory
}

func (s saves) Run(ctx context.Context, c Call) (Outcome, error) {
	id, err := s.memory.Save(ctx, Item{Kind: Note, Text: c.Text[len("keep "):]})
	return Outcome{Text: fmt.Sprint("Saved as ", id), Final: true, Saved: id}, err
}

type removes struct {
	*tool
	memory Memory
}

func (r removes) Run(ctx context.Context, c Call) (Outcome, error) {
	var id int64
	fmt.Sscan(c.Text, &id)
	return Outcome{Text: "Gone.", Final: true, Gone: Item{ID: id}}, r.memory.Delete(ctx, id)
}

// chat writes a conversation down the way the model sees it.
func chat(p Prompt) string {
	var lines []string
	for _, m := range p.Messages {
		lines = append(lines, map[Role]string{FromPerson: "I: ", FromModel: "you: ", FromTool: "tool: "}[m.Role]+m.Text)
	}
	return strings.Join(lines, "\n")
}

// What happened without the model stands in the conversation as it was: the person's words are theirs,
// and what a tool or the program said is the model's.
func TestWhoSaidWhat(t *testing.T) {
	memory := &coretest.FakeMemory{}
	remind := &tool{final: true, about: About{Name: "remind", What: "Remind.", Does: Adds, Starts: []string{"remind me"}, Offer: "Should I set that?", Verbs: []string{"set", "reminded", "saved"}},
		says: Outcome{Text: "I'll remind you today at 13:50: drink a cup of water\nUndo: /forget_3", Final: true}}
	var saw string
	model := &coretest.Grows{Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		coretest.Turns(t, p.Messages)
		saw = chat(p)
		return text("You're welcome!"), nil
	})}
	a := &Agent{Memory: memory, Tools: []Tool{remind}, Model: model}
	say(t, a, "remind me after two minutes to drink a cup of water")
	a.Told("", "Reminder: drink a cup of water")
	if got := say(t, a, "thank you"); got != "You're welcome!" {
		t.Errorf("got %q", got)
	}
	want := "I: remind me after two minutes to drink a cup of water\nyou: I'll remind you today at 13:50: drink a cup of water\n" +
		"you: Reminder: drink a cup of water\nI: thank you"
	if saw != want {
		t.Errorf("the model saw\n%s\nwant\n%s", saw, want)
	}
	a.Told("", "Reminder: stretch")
	say(t, a, "/remind")
	if say(t, a, "ok"); saw != want+"\nyou: You're welcome!\nyou: Reminder: stretch\nI: /remind\nyou: I'll remind you today at 13:50: drink a cup of water\nI: ok" {
		t.Errorf("then it saw\n%s", saw)
	}
	if model.Changed != 0 {
		t.Errorf("the prompt changed %d times", model.Changed)
	}

	// After something was done, the model may say so. To a question, the program does.
	for _, c := range [][3]string{{"thanks", "You're welcome! I've saved that.", "You're welcome! I've saved that."},
		{"did you do it?", "Yes, I've saved the apples. There are now 2 apples left.", "The last thing I did:\nReminder: stretch"}, {"did you do it?", "No, I didn't do anything. I'm here to remind you.", "The last thing I did:\nReminder: stretch"},
		{"did you do it?", "I haven’t sent it yet.", "The last thing I did:\nReminder: stretch"}, {"did you do it?", "No, I did not.", "The last thing I did:\nReminder: stretch"},
		{"did you do it?", "You didn't tell me what.", "You didn't tell me what."}, {"did you do it?", "No.", "No."}} {
		b := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{remind}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text(c[1]), nil })}
		say(t, b, "remind me at 9")
		b.Told("", "Reminder: stretch")
		if c[1] == "No." {
			say(t, b, "thanks")
		}
		if got := say(t, b, c[0]); got != c[2] {
			t.Errorf("%q: got %q", c[0], got)
		}
	}
	// A lot that happened without the model stays short. After a restart, the program can speak first.
	a = &Agent{Memory: memory, Tools: []Tool{remind}, Model: model}
	for i := range 50 {
		a.Told("", fmt.Sprintf("Reminder: %d %s", i, strings.Repeat("x", 100)))
	}
	if say(t, a, "thanks"); len(saw) > 1000 || !strings.HasPrefix(saw, "you: Reminder: 4") || !strings.Contains(saw, "Reminder: 49") {
		t.Errorf("%d bytes: %s", len(saw), saw)
	}
	for range 40 { // and it gets shortened like the rest
		say(t, a, strings.Repeat("y", 100))
		a.Told("", "Reminder: "+strings.Repeat("z", 100))
	}
}

// Whatever happens, nothing that the person got may ever stand in one of their own messages.
func TestNoMixedVoices(t *testing.T) {
	memory := &coretest.FakeMemory{}
	look := &tool{final: true, about: About{Name: "look", What: "Look.", Does: Adds, Offer: "Should I look?", Verbs: []string{"look", "looked"}}}
	wipe := &tool{final: true, about: About{Name: "wipe", What: "Wipe.", Starts: []string{"wipe"}}}
	late := &tool{final: true, about: About{Name: "late", What: "Late.", Does: Adds}, says: Outcome{Text: "When exactly?", Final: true, Unclear: true}}
	var got []string
	n := 0
	a := &Agent{Memory: memory, Tools: []Tool{look, wipe, late}, Pick: half{"is the box fine?"}, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		coretest.Turns(t, p.Messages)
		for _, m := range p.Messages {
			for _, g := range got {
				if m.Role == FromPerson && strings.Contains(m.Text, g) {
					t.Errorf("%q stands in the person's message %q", g, m.Text)
				}
			}
		}
		n++
		return text([]string{"I have looked at it.", "That is nice.", "Tell me more."}[n%3]), nil
	})}
	for i, s := range []string{"hello there", "/look", "thanks", "the lamp is broken again", "yes", "wipe it all", "no", "is the box fine?", "no", "is the box fine?", "yes",
		"/late", "at nine", "how are you?", "/help", "wipe it all", "yes", "/unknown", "what is new today?", "the lamp is broken again", "no", "ok", "bye"} {
		got = append(got, say(t, a, s))
		if i%3 == 0 {
			told := fmt.Sprintf("Reminder: number %d", i)
			a.Told("", told)
			got = append(got, told)
		}
	}
}

func TestBusy(t *testing.T) {
	started, returned := make(chan struct{}), false
	a := &Agent{Memory: &coretest.FakeMemory{}, Model: coretest.FakeModel(func(Prompt) (Message, error) {
		<-started
		return text("Hello."), nil
	}), Busy: func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		time.Sleep(10 * time.Millisecond)
		returned = true
	}}
	if got := say(t, a, "Hi"); got != "Hello." || !returned {
		t.Errorf("got %q, busy returned: %v", got, returned)
	}
}

func TestFakeModel(t *testing.T) {
	coretest.Model(t, cancellable{coretest.FakeModel(func(Prompt) (Message, error) { return text("hello"), nil })})
}

type cancellable struct{ Model }

func (c cancellable) Next(ctx context.Context, p Prompt) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	return c.Model.Next(ctx, p)
}

// Not sure means a question. A yes runs the tool with the first message, and after a no it gets an answer.
func TestAsksWhenUnsure(t *testing.T) {
	for _, tc := range []struct {
		say  []string
		want string
		runs int
	}{
		{[]string{"yes"}, "note done", 1},
		{[]string{"no"}, "Hello.", 0},
		{[]string{"no", "yes"}, "Hello.", 0},
		{[]string{"nice weather"}, "Hello.", 0},
		{[]string{"nice weather", "yes"}, "Hello.", 0},
	} {
		note := &tool{final: true, about: About{Name: "note", What: "Note.", Does: Adds, Offer: "Should I save that?"}}
		var said string
		a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{note}, Pick: half{"was the car serviced?"},
			Model: coretest.FakeModel(func(p Prompt) (Message, error) {
				coretest.Turns(t, p.Messages)
				said = p.Messages[len(p.Messages)-1].Text
				return text("Hello."), nil
			})}
		if got := say(t, a, "was the car serviced?"); got != "Should I save that? Answer yes or no." || len(note.calls) != 0 {
			t.Fatalf("got %q, %d runs", got, len(note.calls))
		}
		got := ""
		for _, s := range tc.say {
			got = say(t, a, s)
		}
		if got != tc.want || len(note.calls) != tc.runs {
			t.Errorf("%q: got %q, %d runs, want %q, %d", tc.say, got, len(note.calls), tc.want, tc.runs)
		}
		if tc.runs == 1 && (note.calls[0].Text != "was the car serviced?" || note.calls[0].Key != "k:was the car serviced?") {
			t.Errorf("ran with %+v", note.calls[0])
		}
		if len(tc.say) == 1 && tc.say[0] == "no" && said != "was the car serviced?" {
			t.Errorf("after a no the model got %q", said)
		}
	}
}

// half is never sure, and only about one text.
type half struct{ text string }

func (h half) Pick(_ context.Context, text string, tools []Tool) (Tool, bool, error) {
	if text != h.text {
		return nil, false, nil
	}
	return tools[0], false, nil
}

func (half) Weigh(context.Context, string, []Tool) (Weight, error) { return Weight{}, nil }

// Who tells something isn't asked whether to use a tool, only because it sounds a little like it.
func TestNoOddQuestions(t *testing.T) {
	look := &tool{final: true, about: About{Name: "look", What: "Look.", Does: Adds, Offer: "Should I look?"}}
	timed := picky{&tool{final: true, about: About{Name: "timed", What: "Timed.", Does: Adds, Offer: "Should I set it?"}}}
	for _, c := range []struct {
		tool       Tool
		text, want string
	}{
		{look, "put it on record, the car was serviced", "Hello."},
		{look, "is the car all right?", "Should I look? Answer yes or no."},
		{timed, "the train leaves at seven", "Should I set it? Answer yes or no."}, // it can see a time there
	} {
		a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{c.tool}, Pick: half{c.text}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text("Hello."), nil })}
		if got := say(t, a, c.text); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

// What a tool finds out only when it runs can be a question too.
func TestUnclearRun(t *testing.T) {
	stuck := &tool{about: About{Name: "late", What: "Late.", Does: Adds}, says: Outcome{Text: "Too late. When then?", Final: true, Unclear: true}}
	b := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{stuck}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text("Hello."), nil })}
	say(t, b, "/late")
	if got := say(t, b, "never mind"); got != "Hello." { // the same question again would never end
		t.Errorf("got %q", got)
	}

	late := &lateTool{}
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{late}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text("Hello."), nil })}
	if got := say(t, a, "wipe it all"); got != "Do it. Should I? Answer yes or no." {
		t.Fatalf("got %q", got)
	}
	if got := say(t, a, "yes"); got != "Too late. When then?" {
		t.Fatalf("got %q", got)
	}
	if got := say(t, a, "at 9"); got != "Do it. Should I? Answer yes or no." {
		t.Errorf("got %q", got)
	}
	if got := say(t, a, "yes"); got != "Done at 9." {
		t.Errorf("got %q", got)
	}
}

type lateTool struct{}

func (*lateTool) About() About {
	return About{Name: "wipe", What: "Wipe.", Starts: []string{"wipe"}}
}

func (*lateTool) Check(context.Context, Call) (string, error) { return "Do it", nil }

func (*lateTool) Run(_ context.Context, c Call) (Outcome, error) {
	if len(c.More) == 0 {
		return Outcome{Text: "Too late. When then?", Final: true, Unclear: true}, nil
	}
	return Outcome{Text: "Done " + c.More[0] + ".", Final: true}, nil
}

// What a tool said just before stays out of a message that something in memory fits.
func TestMemoryStandsAlone(t *testing.T) {
	memory := &coretest.FakeMemory{}
	look := &tool{final: true, about: About{Name: "look", What: "Look.", Does: Adds}}
	seen := ""
	a := &Agent{Memory: memory, Tools: []Tool{look}, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		seen = chat(p)
		return text("Two."), nil
	})}
	memory.Save(t.Context(), Item{Kind: Note, Text: "I have 3 apples"})
	say(t, a, "/look")
	if say(t, a, "how many apples are left?"); strings.Contains(seen, "look done") || !strings.Contains(seen, "3 apples") {
		t.Errorf("the model saw %q", seen)
	}
	say(t, a, "/look")
	if say(t, a, "is that good?"); !strings.Contains(seen, "look done") {
		t.Errorf("the model saw %q", seen)
	}
}
