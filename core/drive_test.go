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

func calls(all ...string) Message { // name, arguments, name, arguments
	var m Message
	for i := 0; i < len(all); i += 2 {
		m.Calls = append(m.Calls, Call{ID: fmt.Sprint("c", i), Tool: all[i], Args: json.RawMessage(all[i+1])})
	}
	return m
}

// driver plays a model that calls tools. It checks that every call has its result, as servers demand it,
// and that the program never speaks as the person, but for a remark that says so and stands at the end.
func driver(t *testing.T, saw *Prompt, lines ...Message) Model {
	return coretest.FakeModel(func(p Prompt) (Message, error) {
		*saw = p
		var open []string
		for i, m := range p.Messages {
			if m.Role == FromTool {
				if len(open) == 0 || open[0] != m.ID {
					t.Errorf("a result without its call: %+v", p.Messages)
				} else {
					open = open[1:]
				}
				continue
			}
			if len(open) > 0 {
				t.Errorf("no result for %q: %+v", open, p.Messages)
			}
			for _, c := range m.Calls {
				open = append(open, c.ID)
			}
			if strings.Contains(m.Text, "A remark from the program") && i != len(p.Messages)-1 && p.Messages[len(p.Messages)-1].Role == FromPerson {
				t.Errorf("a remark stayed in the conversation: %+v", p.Messages)
			}
		}
		if len(lines) == 0 {
			t.Fatalf("one answer too many, with %+v", p.Messages)
		}
		m := lines[0]
		lines = lines[1:]
		if m.Text == "THINK" {
			return Message{}, fmt.Errorf("server: %w", ErrNoAnswer)
		}
		if m.Text == "FAIL" {
			return Message{}, errors.New("no connection")
		}
		return m, nil
	})
}

func TestDrive(t *testing.T) {
	type want struct {
		reply string
		runs  string // which tools ran, in order
		kept  int
	}
	for name, tc := range map[string]struct {
		say   []string
		model []Message
		pick  string // the message that the second opinion has a tool for
		want  want
	}{
		"small talk":      {[]string{"hello there you"}, []Message{text("Hello.")}, "", want{"Hello.", "", 1}},
		"looks, and says": {[]string{"what is there?"}, []Message{calls("look", "{}"), text("Two lamps.")}, "", want{"Two lamps.\n\nFrom /look:\nlook done", "look", 0}},
		"one after the other": {[]string{"compare them for me"}, []Message{calls("look", "{}"), calls("read", "{}"), text("They are the same.")}, "",
			want{"They are the same.\n\nFrom /look:\nlook done", "look read", 0}}, // read is for the model alone
		"two at once":     {[]string{"both, please"}, []Message{calls("look", "{}", "wake", `{"when":"7"}`), text("Done.")}, "", want{"Done.\n\nFrom /look:\nlook done\n\nFrom /wake:\nwake done", "look wake", 0}},
		"the same twice":  {[]string{"what is there?"}, []Message{calls("look", "{}"), calls("look", "{}"), text("Lamps.")}, "", want{"Lamps.\n\nFrom /look:\nlook done", "look", 0}},
		"second try":      {[]string{"wake me"}, []Message{calls("wake", "{}"), calls("wake", `{"when":"7"}`), text("Fine.")}, "", want{"Fine.\n\nFrom /wake:\nwake done", "wake", 0}},
		"unknown tool":    {[]string{"can you fly?"}, []Message{calls("fly", "{}"), text("No.")}, "", want{"No.", "", 0}},
		"only by hand":    {[]string{"pin it?"}, []Message{calls("pin", "{}"), text("Send /pin.")}, "", want{"Send /pin.", "", 0}},
		"not JSON":        {[]string{"wake me?"}, []Message{calls("wake", "when=7"), text("Sorry.")}, "", want{"Sorry.", "", 0}},
		"wrong each time": {[]string{"wake me?"}, []Message{calls("wake", `{"when":7}`), calls("wake", `{"when":"past"}`), calls("wake", `{"who":"me"}`, "look", "{}")}, "", want{`I could not do that: "when" is missing.`, "", 0}},
		// Taking something away needs a yes, whatever the model or a text that it read thinks of that.
		"asks before it removes":     {[]string{"get rid of that"}, []Message{calls("wipe", "{}", "look", "{}")}, "", want{"Do wipe{}. Should I? Answer yes or no.", "", 0}},
		"looks and then asks":        {[]string{"get rid of that"}, []Message{calls("look", "{}"), calls("wipe", "{}")}, "", want{"From /look:\nlook done\n\nDo wipe{}. Should I? Answer yes or no.", "look", 0}},
		"yes":                        {[]string{"get rid of that", "yes"}, []Message{calls("wipe", "{}")}, "", want{"wipe done", "wipe", 0}},
		"no":                         {[]string{"get rid of that", "no", "why is that so?"}, []Message{calls("wipe", "{}"), text("Because.")}, "", want{"Because.", "", 0}},
		"added after a strange text": {[]string{"read it"}, []Message{calls("read", "{}"), calls("wake", `{"when":"7"}`)}, "", want{`Do wake{"when":"7"}. Should I? Answer yes or no.`, "read", 0}},
		"added a message later":      {[]string{"read it", "ok, and now?"}, []Message{calls("read", "{}"), text("It says so."), calls("wake", `{"when":"7"}`)}, "", want{`Do wake{"when":"7"}. Should I? Answer yes or no.`, "read", 0}},
		"added in a new talk":        {[]string{"read it", "/new", "wake me at 7"}, []Message{calls("read", "{}"), text("It says so."), calls("wake", `{"when":"7"}`), text("Set.")}, "", want{"Set.\n\nFrom /wake:\nwake done", "read wake", 0}},
		"by its name":                {[]string{"/wipe"}, nil, "", want{"wipe done", "wipe", 0}},

		// A claim that no tool stands behind gets one remark, and goes if that doesn't help.
		"claims, and then does":  {[]string{"wake me at 7?"}, []Message{text("I've set it."), calls("wake", `{"when":"7"}`), text("It is set.")}, "", want{"It is set.\n\nFrom /wake:\nwake done", "wake", 0}},
		"claims, and takes back": {[]string{"wake me at 7?"}, []Message{text("I've set it."), text("I haven't done that.")}, "", want{"I haven't done that.", "", 0}},
		"keeps on claiming":      {[]string{"wake me at 7?"}, []Message{text("I've set it. Sleep well."), text("I've set it. Good night.")}, "", want{"Good night.", "", 0}},
		"claims another act too": {[]string{"what is there?"}, []Message{calls("look", "{}"), text("Lamps. I've set an alarm."), text("Lamps. I've set an alarm.")}, "", want{"Lamps.\n\nFrom /look:\nlook done", "look", 0}},

		// It answers without a look, although a tool looks right.
		"looks after a remark": {[]string{"what do you have?"}, []Message{text("I don't have anything."), calls("look", "{}"), text("Lamps.")}, "what do you have?", want{"Lamps.\n\nFrom /look:\nlook done", "look", 0}},
		"stays with its answer": {[]string{"what do you have?", "what else is new?"}, []Message{text("Time, mostly."), text("As I said."), text("Nothing.")}, "what do you have?",
			want{"Nothing.", "", 0}},

		// After a tool ran nobody starts over.
		"fails after a tool":     {[]string{"wake me at 7"}, []Message{calls("wake", `{"when":"7"}`), text("FAIL")}, "", want{"I can't finish this answer, because the model stopped. This is what I found out or did so far.\n\nFrom /wake:\nwake done", "wake", 0}},
		"fails and goes on":      {[]string{"wake me at 7", "what now then?"}, []Message{calls("wake", `{"when":"7"}`), text("FAIL"), text("Sleep.")}, "", want{"Sleep.", "wake", 0}},
		"fails all the time":     {[]string{"wake me at 7"}, []Message{text("FAIL"), text("FAIL"), text("FAIL")}, "", want{"The model gave no answer. Try again in a minute.", "", 0}},
		"only thinks at first":   {[]string{"wake me at 7", "what now then?"}, []Message{text("THINK"), calls("wake", `{"when":"7"}`), text("Set."), text("Sleep.")}, "", want{"Sleep.", "wake", 0}},
		"thinks after a tool":    {[]string{"what is there?"}, []Message{calls("look", "{}"), text("THINK"), text("Lamps.")}, "", want{"Lamps.\n\nFrom /look:\nlook done", "look", 0}},
		"only thinks after one":  {[]string{"what is there?"}, []Message{calls("look", "{}"), text("THINK"), text("THINK")}, "", want{"I can't finish this answer, because the model stopped. This is what I found out or did so far.\n\nFrom /look:\nlook done", "look", 0}},
		"only thinks, all along": {[]string{"hello there"}, []Message{text("THINK"), text("THINK"), text("THINK"), text("THINK"), text("THINK"), text("THINK")}, "", want{noAnswer, "", 0}},
		"needs more":             {[]string{"tell me later"}, []Message{calls("late", "{}")}, "", want{"When exactly?", "", 0}},
		"gets more":              {[]string{"tell me later", "at nine"}, []Message{calls("late", "{}")}, "", want{"late done", "late", 0}},
		"a tool can't be told":   {[]string{"note my shoe size"}, []Message{calls("look", `{"extra":1}`), text("Fine.")}, "", want{"Fine.\n\nFrom /look:\nlook done", "look", 0}},
	} {
		t.Run(name, func(t *testing.T) {
			ran := &[]string{}
			mk := func(about About, final bool) *logged { return &logged{tool{about: about, final: final}, ran} }
			look := mk(About{Name: "look", What: "Look.", Does: Looks}, true)
			tools := []Tool{look, mk(About{Name: "read", What: "Read.", Does: Looks, Outside: true}, false),
				mk(About{Name: "wake", What: "Wake.", Does: Adds, Args: when, Verbs: []string{"set"}}, true),
				mk(About{Name: "wipe", What: "Wipe."}, true), mk(About{Name: "pin", What: "Pin.", ByHand: true}, true),
				waits{mk(About{Name: "late", What: "Late.", Does: Looks}, true)}}
			var saw Prompt
			memory := &coretest.FakeMemory{}
			a := &Agent{Memory: memory, Tools: tools, Drives: true, Keep: true, Kept: func(context.Context) error { return nil }, Model: driver(t, &saw, tc.model...)}
			if tc.pick != "" {
				a.Pick = half{tc.pick}
			}
			got := ""
			for _, s := range tc.say {
				got = say(t, a, s)
			}
			kept, _ := memory.List(t.Context(), Said)
			if (want{got, strings.Join(*ran, " "), len(kept)}) != tc.want {
				t.Errorf("got  %q\nran %q, kept %d\nwant %+v", got, *ran, len(kept), tc.want)
			}
			for _, about := range saw.Tools {
				if about.Name == "pin" {
					t.Error("the model was offered what only the person may use")
				}
			}
		})
	}
}

func TestDriveStops(t *testing.T) {
	look := &tool{about: About{Name: "wake", What: "Wake.", Does: Looks, Args: when}}
	n := 0
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{look}, Drives: true, Model: coretest.FakeModel(func(Prompt) (Message, error) {
		n++
		return calls("wake", fmt.Sprintf(`{"when":"%d"}`, n)), nil
	})}
	if got := say(t, a, "go on"); got != "I stopped after 20 steps without an answer. Try to ask in another way." || len(look.calls) != 20 {
		t.Errorf("got %q after %d runs", got, len(look.calls))
	}
}

// logged writes down in which order the tools ran.
type logged struct {
	tool
	ran *[]string
}

func (l *logged) Run(ctx context.Context, c Call) (Outcome, error) {
	*l.ran = append(*l.ran, l.about.Name)
	return l.tool.Run(ctx, c)
}

type waits struct{ *logged }

func (l waits) Check(_ context.Context, c Call) (string, error) {
	if len(c.More) == 0 {
		return "", Unclear("When exactly?")
	}
	return "Late", nil
}

// A model gets the person's words, or a text of its own. Two calls for one message have two keys.
func TestCallText(t *testing.T) {
	save := &tool{final: true, about: About{Name: "save", What: "Save.", Does: Adds, Args: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)}}
	var saw Prompt
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{save}, Drives: true, Model: driver(t, &saw, calls("save", "{}", "save", `{"text":" the lamp "}`), text("Good."))}
	say(t, a, "save this and the lamp")
	if len(save.calls) != 2 || save.calls[0].Text != "save this and the lamp" || save.calls[1].Text != "the lamp" || save.calls[0].Key == save.calls[1].Key ||
		!strings.HasPrefix(save.calls[0].Key, "k:") || save.calls[0].By != ByModel {
		t.Errorf("got %+v", save.calls)
	}
}

// two stands for two models, and the first one may be gone.
type two struct {
	Model
	big, small Model
	gone       bool
}

func (s *two) Now(context.Context) (Model, Traits) {
	if s.gone {
		return s.small, Traits{Name: "small"}
	}
	return s.big, Traits{Name: "big", Drives: true, Room: 20000}
}
func (s *two) Lines(context.Context) []string { return []string{"Model big.", "Model small."} }

func TestSwitch(t *testing.T) {
	look := &tool{final: true, about: About{Name: "look", What: "Look.", Does: Looks}}
	var saw, low Prompt
	s := &two{small: coretest.FakeModel(func(p Prompt) (Message, error) { low = p; return text("Small here."), nil })}
	big := driver(t, &saw, calls("look", "{}"), text("Big here."), text("FAIL"), text("Big again."))
	s.big = coretest.FakeModel(func(p Prompt) (Message, error) {
		m, err := big.Next(t.Context(), p)
		s.gone = err != nil // as an adapter does it
		return m, err
	})
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{look}, Model: s, Self: "a test"}
	if got := say(t, a, "what is there?"); got != "Big here.\n\nFrom /look:\nlook done" || !strings.Contains(saw.System, "You are the model big.") || !strings.Contains(saw.System, "a test") {
		t.Errorf("got %q, the model read %q", got, saw.System)
	}
	// The big one fails with this message, so the small one gets it, once, and without anything that it can't read.
	if got := say(t, a, "why is that?"); got != "Small here.\n\n(Now small answers, and not big.)" {
		t.Errorf("got %q", got)
	}
	n := 0
	for _, m := range low.Messages {
		if m.Role == FromTool || len(m.Calls) > 0 {
			t.Errorf("the small model got a tool call: %+v", m)
		}
		if m.Text == "why is that?" {
			n++
		}
	}
	if n != 1 || len(low.Tools) != 0 || !strings.Contains(low.System, "The only tools here are /look") {
		t.Errorf("the small one got the message %d times, and %+v", n, low)
	}
	if got := say(t, a, "and now?"); got != "Small here." {
		t.Errorf("got %q", got)
	}
	s.gone = false
	if got := say(t, a, "who are you?"); got != "Big again.\n\n(Now big answers, and not small.)" {
		t.Errorf("got %q", got)
	}
	if got := say(t, a, "/help"); !strings.HasPrefix(got, "I run in a test.\nModel big.\nModel small.\nIn memory: 0 saved, 0 pinned, and 0 that you just told me.\n") {
		t.Errorf("got %q", got)
	}
}

// What a tool says is long. The person sees all of it, the model a part, and the conversation keeps fitting.
func TestDriveFits(t *testing.T) {
	long := &tool{about: About{Name: "long", What: "Long.", Does: Looks}, says: Outcome{Text: strings.Repeat("a line\n", 2000), Final: true}}
	n, most := 0, 0
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{long}, Drives: true, Room: 8000, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		size := 0
		for _, m := range p.Messages {
			size += len(m.Text)
		}
		most = max(most, size)
		if n++; n%2 == 1 {
			return calls("long", "{}"), nil
		}
		return text("Long."), nil
	})}
	for range 10 {
		if got := say(t, a, "what is there?"); len(got) < 14000 {
			t.Errorf("the person got %d bytes", len(got))
		}
	}
	if most > 8000 {
		t.Errorf("the model got %d bytes", most)
	}

	// Many looks for one message.
	n, most = 0, 0
	long.about.Args = when
	a = &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{long}, Drives: true, Room: 8000, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		size := 0
		for _, m := range p.Messages {
			size += len(m.Text)
		}
		most = max(most, size)
		if last := p.Messages[len(p.Messages)-1]; last.Role == FromTool && !strings.HasPrefix(last.Text, "a line") {
			t.Errorf("the newest result is gone: %q", last.Text)
		}
		if n++; n < 15 {
			return calls("long", fmt.Sprintf(`{"when":"%d"}`, n)), nil
		}
		return text("Long."), nil
	})}
	if say(t, a, "look at all of it"); most > 6500 || len(long.calls) != 24 {
		t.Errorf("the model got %d bytes, after %d runs", most, len(long.calls))
	}
}

func TestDriveTriesAgain(t *testing.T) {
	look := &tool{about: About{Name: "look", What: "Look.", Does: Looks}, err: errors.New("disk full")}
	var saw Prompt
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{look}, Drives: true, Model: driver(t, &saw, text("Hello."), calls("look", "{}"), calls("look", "{}"), text("Nice."))}
	say(t, a, "Hi")
	if _, err := a.Reply(t.Context(), Input{Text: "Look", At: time.Now()}); err == nil {
		t.Fatal("no error")
	}
	look.err = nil
	if got := say(t, a, "Look"); got != "Nice." || len(saw.Messages) != 5 {
		t.Errorf("got %q after %d messages", got, len(saw.Messages))
	}
}

// The model can read on in a long text, and gets every byte of it once.
func TestMore(t *testing.T) {
	var all strings.Builder
	for i := range 500 {
		fmt.Fprintf(&all, "line %d\n", i)
	}
	long := &tool{about: About{Name: "long", What: "Long.", Does: Looks}, says: Outcome{Text: all.String()}}
	read, part := "", 1
	a := &Agent{Memory: &coretest.FakeMemory{}, Tools: []Tool{long}, Drives: true, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		last := p.Messages[len(p.Messages)-1]
		if last.Role != FromTool {
			return calls("long", "{}"), nil
		}
		text, note, _ := strings.Cut(last.Text, "\n(Part ")
		read += text
		part++
		if of := 0; true {
			fmt.Sscanf(note, "%d of %d", new(int), &of)
			if part > of {
				return Message{Text: "Read."}, nil
			}
		}
		return calls("more", fmt.Sprintf(`{"part":%d}`, part)), nil
	})}
	if got := say(t, a, "read all of it"); got != "Read." || read != all.String() {
		t.Errorf("got %q and %d of %d bytes in %d parts", got, len(read), all.Len(), part-1)
	}
}

// A conversation that the server refuses, for example because it is too long, must not make the assistant silent for good.
func TestDriveChokes(t *testing.T) {
	a := &Agent{Memory: &coretest.FakeMemory{}, Drives: true, Model: coretest.FakeModel(func(p Prompt) (Message, error) {
		if len(p.Messages) > 1 {
			return Message{}, errors.New("too long")
		}
		return text("Hello."), nil
	})}
	for i, want := range []string{"Hello.", noAnswer, "Hello."} {
		if got := say(t, a, "hi there"); got != want {
			t.Errorf("message %d: got %q, want %q", i+1, got, want)
		}
	}
}

const noAnswer = "The model gave no answer. Try again in a minute."
