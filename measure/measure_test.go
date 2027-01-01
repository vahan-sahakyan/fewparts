// Package measure tells you how good your models are at this job, on your machine:
//
//	MODEL_URL=http://127.0.0.1:8081/v1 EMBED_URL=http://127.0.0.1:8082/v1 go test -v -count=1 -timeout 60m ./measure
//
// Without the addresses it does nothing. It uses made-up texts and never opens your memory.
// Pick one part with -run Find, -run Pick, -run Short, -run Old, -run ToolsByProgram, -run ToolsByModel, -run Drive$, -run DriveByProgram, -run DriveTalk, -run Crowd, -run Asked, -run Real or -run Talk.
package measure

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/handbook"
	"github.com/vahan-sahakyan/fewparts/hands"
	"github.com/vahan-sahakyan/fewparts/llm"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/sqlite"
	"github.com/vahan-sahakyan/fewparts/tools"
)

//go:embed messages.json
var raw []byte

var data struct {
	Notes   []string
	Find    [][3]any    // a message, the number of its note, and whether it uses the words of the note
	Nothing []string    // messages that no note fits
	Tools   []example   // the fixes were made with these in sight
	Fresh   []example   // and never with these
	Own     [][2]string // a message about the assistant itself, or one that sends it to a tool. "a|b": either is right. "a+b": both. The first four are from a person
	Run     [][3]string // what needs a command, what the pretended one prints, and what the answer has to have in it
	NoRun   []string    // and what has another tool, or needs none
	Worth   []string    // what somebody may want to know another day
	Unworth []string    // and what nobody will
	Crowd   [][2]string // messages that went wrong as soon as there were more tools to pick from
}

// example is a message, its tool, the time in it or "ask", and a word that the reminder has to have.
type example [4]string

// now is when all of these messages are written: Wednesday, 30 December 2026, 14:30.
var now = time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local)

// each runs f for the known and for the fresh messages. Look at the fresh ones to see how good it really is.
func each(f func(name string, set []example)) {
	f("known", data.Tools)
	f("fresh", data.Fresh)
}

// spent adds up what a llama.cpp server says about its work. Other servers don't say it.
var spent struct {
	Cached float64 `json:"cache_n"`
	Read   float64 `json:"prompt_n"`
	Wrote  float64 `json:"predicted_n"`
}

type listen struct{ http.RoundTripper }

func (l listen) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := l.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(body))
	one := struct {
		Timings *struct {
			Cached float64 `json:"cache_n"`
			Read   float64 `json:"prompt_n"`
			Wrote  float64 `json:"predicted_n"`
		} `json:"timings"`
	}{}
	if json.Unmarshal(body, &one) == nil && one.Timings != nil {
		spent.Cached += one.Timings.Cached
		spent.Read += one.Timings.Read
		spent.Wrote += one.Timings.Wrote
	}
	return res, err
}

func TestMain(m *testing.M) {
	if err := json.Unmarshal(raw, &data); err != nil {
		panic(err)
	}
	http.DefaultTransport = listen{http.DefaultTransport}
	os.Exit(m.Run())
}

// stand takes the place of the model, so that a test can look at the quick check itself.
var stand core.Model

// model is the one to measure. The long tests take an hour and more, so they don't start by accident.
func model(t *testing.T) core.Model {
	if stand != nil {
		return stand
	}
	url := os.Getenv("MODEL_URL")
	if url == "" {
		t.Skip("MODEL_URL is not set")
	}
	if t.Name() != "TestQuick" && t.Name() != "TestWarm" && os.Getenv("FULL") != "on" {
		t.Skip("this one is long, and for a new model. TestQuick is for a new version of the program. FULL=on starts it anyway")
	}
	return llm.Client{URL: url, Name: os.Getenv("MODEL_NAME"), Key: os.Getenv("MODEL_KEY"), Timeout: 5 * time.Minute}
}

func meaning() core.Meaning {
	url := os.Getenv("EMBED_URL")
	if url == "" {
		return nil
	}
	return &llm.Embedder{Client: llm.Client{URL: url, Name: os.Getenv("EMBED_NAME"), Timeout: time.Minute},
		Question: os.Getenv("EMBED_QUESTION"), Text: os.Getenv("EMBED_TEXT")}
}

func least(names ...string) float64 {
	for _, name := range names {
		if n, err := strconv.ParseFloat(os.Getenv(name), 64); err == nil {
			return n
		}
	}
	return 0.4
}

// checks are the ones from FEWPARTS_CHECKS, or those that come with the program.
func checks(t *testing.T) (all []core.Tool) {
	list, err := tools.LoadChecks(cmp.Or(os.Getenv("FEWPARTS_CHECKS"), "../run/checks.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		all = append(all, c)
	}
	return all
}

// choices is what a message can be for, without the tools that only run by their name.
func choices() []core.Tool {
	return (&core.Agent{Tools: []core.Tool{tools.Remember{}, tools.Find{}, tools.Status{}, remind.Remind{}, remind.List{}}}).Choices()
}

var steps = []float64{0.2, 0.25, 0.3, 0.35, 0.4, 0.45, 0.5, 0.55, 0.6, 0.65, 0.7, 0.75, 0.8, 0.85}

// picker is set up like the one in the program.
func picker(m core.Meaning) *core.ByMeaning {
	set := func(name string, fallback float64) float64 {
		if n, err := strconv.ParseFloat(os.Getenv(name), 64); err == nil {
			return n
		}
		return fallback
	}
	return &core.ByMeaning{Meaning: m, Least: least("EMBED_LEAST_TOOL", "EMBED_LEAST"), Margin: set("EMBED_MARGIN", 0.1), Unsure: set("EMBED_UNSURE", 0)}
}

func memory(t *testing.T) *sqlite.DB {
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Does memory find the right note, and does it stay quiet when there is none? One line for each EMBED_LEAST.
func TestFind(t *testing.T) {
	db := memory(t)
	for _, n := range data.Notes {
		if _, err := db.Save(t.Context(), core.Item{Kind: core.Note, Text: n, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	search := func(text string) []core.Item {
		found, err := db.Search(t.Context(), text, 3, core.Note) // as many as a message gets
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	score := func(name string, details bool) {
		first, three, quiet, missed := 0, 0, 0, ""
		began := time.Now()
		for _, f := range data.Find {
			place := slices.IndexFunc(search(f[0].(string)), func(i core.Item) bool { return i.ID == int64(f[1].(float64)) })
			if place == 0 {
				first++
			}
			if place >= 0 {
				three++
			} else {
				missed += "\n    missed: " + f[0].(string)
			}
		}
		for _, text := range data.Nothing {
			if len(search(text)) == 0 {
				quiet++
			}
		}
		took := time.Since(began).Seconds() / float64(len(data.Find)+len(data.Nothing))
		if !details {
			missed = ""
		}
		fmt.Printf("%-14s right note %2d of %d, first in the list %2d. Quiet when nothing fits: %2d of %d. %.2f s for a message%s\n",
			name, three, len(data.Find), first, quiet, len(data.Nothing), took, missed)
	}
	score("words", false)
	if db.Meaning = meaning(); db.Meaning == nil {
		fmt.Println("EMBED_URL is not set, so there is nothing to compare")
		return
	}
	began := time.Now()
	search("hello")
	fmt.Printf("%d notes got their vectors in %.1f s\n", len(data.Notes), time.Since(began).Seconds())
	for _, db.Least = range steps {
		score(fmt.Sprintf("meaning %.2f", db.Least), false)
	}
	db.Least = least("EMBED_LEAST")
	score("EMBED_LEAST", true)
}

// asked says which tool a reply only asks about: "Should I save that?"
func asked(reply string, all []core.Tool) string {
	for _, t := range all {
		if offer := t.About().Offer; offer != "" && strings.Contains(reply, offer) {
			return t.About().Name
		}
	}
	return ""
}

// tally counts what came of messages. A good question is neither right nor wrong.
type tally struct{ right, wellAsked, needless, missed, wrong, wanted, plain int }

func (c *tally) add(want, ran, asked string) (mark string) {
	if want == "" {
		c.plain++
	} else {
		c.wanted++
	}
	switch {
	case ran != "" && ran == want:
		c.right++
		return "ok"
	case ran != "":
		c.wrong++
		return "WRONG"
	case asked != "" && asked == want:
		c.wellAsked++
		return "asked"
	case asked != "":
		c.needless++
		return "asked?"
	case want != "":
		c.missed++
		return "MISSED"
	}
	return "ok"
}

func (c tally) String() string {
	return fmt.Sprintf("right %2d and well asked %2d of %d, missed %2d. Of all %d: wrong tool %d, needless question %d",
		c.right, c.wellAsked, c.wanted, c.missed, c.wanted+c.plain, c.wrong, c.needless)
}

// Does a message lead to its tool, by its first words or by its meaning? This needs no chat model.
// One line for each EMBED_LEAST_TOOL, EMBED_MARGIN and EMBED_UNSURE, and then every message with the ones you set.
func TestPick(t *testing.T) {
	m := meaning()
	if m == nil {
		t.Skip("EMBED_URL is not set")
	}
	all := choices()
	pick := picker(m)
	began := time.Now()
	for pick.Warm(t.Context(), all) != nil { // a slow server needs more than one try
		if time.Since(began) > 5*time.Minute {
			t.Fatal("the server gives no vectors")
		}
	}
	fmt.Printf("the examples got their vectors in %.1f s\n", time.Since(began).Seconds())
	type guess struct {
		example
		tool        core.Tool
		near, other float64
	}
	look := func(set []example) (guesses []guess) {
		for _, e := range set {
			tool, near, other, err := pick.Nearest(t.Context(), e[0], all)
			if err != nil {
				t.Fatal(err)
			}
			guesses = append(guesses, guess{example: e, tool: tool, near: near, other: other})
		}
		return guesses
	}
	var questions []example // about notes, which need no tool
	for _, f := range data.Find {
		questions = append(questions, example{f[0].(string)})
	}
	score := func(set []guess, p *core.ByMeaning, details bool) (c tally) {
		for _, g := range set {
			ran, asked, nearest := decide(p, all, g.example[0], g.tool, g.near, g.other)
			mark := c.add(g.example[1], ran, asked)
			if details {
				fmt.Printf("%-6s wanted %-9s | nearest %-9s %.3f, for no tool %.3f | %s\n", mark, cmp.Or(g.example[1], "none"), nearest, g.near, g.other, g.example[0])
			}
		}
		return c
	}
	known, fresh := append(look(data.Tools), look(questions)...), look(data.Fresh)
	for _, l := range []float64{0.3, 0.35, 0.4, 0.45} {
		for _, margin := range []float64{0.05, 0.1, 0.15} {
			for _, unsure := range []float64{0, 0.05, 0.1} {
				p := &core.ByMeaning{Least: l, Margin: margin, Unsure: unsure}
				fmt.Printf("least %.2f margin %.2f unsure %.2f  known: %s\n%36sfresh: %s\n", l, margin, unsure, score(known, p, false), "", score(fresh, p, false))
			}
		}
	}
	fmt.Printf("\nEvery message at least %.2f, margin %.2f, unsure %.2f\n", pick.Least, pick.Margin, pick.Unsure)
	fmt.Println("== known:", score(known, pick, true))
	fmt.Println("== fresh:", score(fresh, pick, true))
	if path := os.Getenv("MEASURE_VECTORS"); path != "" {
		if err := save(t.Context(), path, m, all, append(append([]example{}, append(data.Tools, questions...)...), data.Fresh...)); err != nil {
			t.Error(err)
		}
	}
}

// decide goes the same way as the program.
func decide(p *core.ByMeaning, all []core.Tool, text string, tool core.Tool, near, other float64) (ran, asked, nearest string) {
	if started := core.Started(text, all); started != nil {
		return started.About().Name, "", "by its first words" // whatever the numbers say
	}
	if tool == nil {
		return "", "", "none"
	}
	name := tool.About().Name
	if worth, sure := p.Judge(near, other); sure {
		return name, "", name
	} else if worth && core.Offers(tool, text) {
		return "", name, name
	}
	return "", "", name
}

// None of these messages was there when the rules were written.
var (
	thanks = []string{"thanks a lot", "good evening", "ok, thank you", "hello again", "perfect, thanks", "see you tomorrow", "haha, nice one", "good night", "no problem", "hey, morning", "never mind then", "many thanks"}
	short  = []string{"I love Ani", "Aram is ill", "the fridge broke", "we got married", "my tea is cold", "it rained again", "Lilit hates onions", "the cat is back", "I sold the car",
		"we moved in", "I hate Mondays", "the exam went well", "nice shoes cost 90", "good butcher: Hakob"}

	// remarks were said in earlier conversations, about all kinds of things.
	remarks = []string{"my cat is called Pushok", "Aram borrowed the ladder in May", "it was boiling in the metro today", "I parked on level 3", "the vet is on Abovyan street", "my knee hurts when it rains",
		"we were stuck in the lift for an hour", "Lilit is allergic to walnuts", "the boiler was serviced in October", "I finished the book about whales", "the dentist takes only cash", "my sister's flight lands on Friday",
		"the lamp in the hall flickers", "I paid 40000 for the winter tyres", "our landlord is called Gagik", "recommend me a film", "give me a word for tired", "the new neighbour plays the drums",
		"I ran out of coffee", "the garage code is 5512"}
	// ask needs one of them.
	ask = [][2]string{{"what's the name of my cat?", "Pushok"}, {"who has our ladder?", "Aram"}, {"where did I leave the car?", "level 3"}, {"what can't Lilit eat?", "walnuts"}, {"when was the boiler looked at?", "October"},
		{"where do I take the cat when it's ill?", "vet"}, {"can I pay the dentist by card?", "cash"}, {"when does my sister arrive?", "Friday"}, {"how much were the tyres?", "40000"}, {"who do we rent from?", "Gagik"},
		{"how do I get into the garage?", "5512"}, {"tell me what my cat is called", "Pushok"}, {"I forgot who has the ladder", "Aram"}, {"look up what the winter tyres cost", "40000"}, {"I need the garage code", "5512"}}
	// alone is better off without any.
	alone = []string{"is the server too hot?", "how warm is the box?", "is everything still running?", "how much memory is left?", "what will you remind me of today?", "is there an alarm for Friday?", "did the disk fill up in the night?",
		"we had soup at one, it was fine", "the film last night was dull", "I'm off to the shop", "the bus came late again", "my boss is on holiday", "what's the capital of Peru?", "how long do eggs boil?", "name three rivers",
		"write a line about autumn", "I might paint the kitchen", "tomorrow I start early", "why do leaves fall?", "that took two hours"}
)

// Is a short fact kept, and a thank-you not? One line for each way to draw the line. The program uses 0.60.
func TestShort(t *testing.T) {
	if meaning() == nil {
		t.Skip("EMBED_URL is not set")
	}
	pick := picker(meaning())
	near := func(texts []string) (all []float64) {
		for _, text := range texts {
			n, err := pick.Courtesy(t.Context(), text)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Printf("  %.3f %s\n", n, text)
			all = append(all, n)
		}
		return all
	}
	small, facts := near(thanks), near(short)
	for _, line := range []float64{0.5, 0.55, 0.6, 0.65, 0.7} {
		over := func(all []float64) (n int) {
			for _, a := range all {
				if a >= line {
					n++
				}
			}
			return n
		}
		fmt.Printf("== line %.2f: %d of %d facts lost, %d of %d courtesies kept\n", line, over(facts), len(facts), len(small)-over(small), len(small))
	}
}

// Which old remarks go along with a message? The program goes by the last line, +0.00.
func TestOld(t *testing.T) {
	tools := choices()
	db := memory(t)
	if db.Meaning = meaning(); db.Meaning == nil {
		t.Skip("EMBED_URL is not set")
	}
	db.Least = least("EMBED_LEAST")
	pick := picker(db.Meaning)
	for _, r := range remarks {
		if _, err := db.Save(t.Context(), core.Item{Kind: core.Said, Text: r, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	type found struct {
		text, want string
		general    float64
		items      []core.Item
	}
	var all []found
	taken := 0
	look := func(text, want string) {
		tool, sure, err := pick.Pick(t.Context(), text, tools)
		if err != nil {
			t.Fatal(err)
		}
		if core.Started(text, tools) != nil || tool != nil && (sure || core.Offers(tool, text)) {
			taken++
			return
		}
		weight, err := pick.Weigh(t.Context(), text, tools)
		if err != nil {
			t.Fatal(err)
		}
		items, err := db.Search(t.Context(), text, 9, core.Said)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, found{text, want, weight.General, items})
	}
	for _, q := range ask {
		look(q[0], q[1])
	}
	for _, text := range alone {
		look(text, "")
	}
	fmt.Printf("%d messages go to a tool, and never get as far as an old remark\n", taken)
	for _, extra := range []float64{-1, -0.1, -0.05, 0.05, 0.1, 0} {
		right, wrong, alone, details := 0, 0, 0, ""
		for _, f := range all {
			n, hit := 0, false
			for _, i := range f.items {
				if i.Near > f.general+extra && n < 3 {
					n++
					hit = hit || f.want != "" && strings.Contains(i.Text, f.want)
				}
			}
			switch {
			case hit:
				right++
			case f.want != "":
				wrong++
			case n == 0:
				alone++
			}
			if extra == 0 && (f.want != "" && !hit || f.want == "" && n > 0) {
				first := "nothing"
				if len(f.items) > 0 {
					first = fmt.Sprintf("%.3f %s", f.items[0].Near, f.items[0].Text)
				}
				details += fmt.Sprintf("    general %.3f, best %s | %s\n", f.general, first, f.text)
			}
		}
		name := fmt.Sprintf("%+.2f", extra)
		if extra == -1 {
			name = "no rule"
		}
		fmt.Printf("== %-7s the right remark for %d of %d. Nothing old for %d of %d that need nothing\n%s", name, right, right+wrong, alone, len(all)-right-wrong, details)
	}
}

// save writes the vectors of all examples and messages into a file, one byte for a number,
// so that other examples and numbers can be tried without the model. All of these texts are made up.
func save(ctx context.Context, path string, m core.Meaning, all []core.Tool, messages []example) error {
	var texts []string
	for _, t := range all {
		texts = append(texts, append(slices.Clone(t.About().Examples), t.About().Others...)...)
	}
	texts = append(texts, core.SmallTalk()...)
	for _, e := range messages {
		texts = append(texts, e[0])
	}
	small := map[string][]byte{}
	for some := range slices.Chunk(texts, 8) {
		vectors, err := m.Vectors(ctx, core.Question, some...)
		if err != nil {
			return err
		}
		for i, v := range vectors {
			bytes := make([]byte, len(v))
			for j, x := range v {
				bytes[j] = byte(int8(max(-127, min(127, math.Round(float64(x)*400)))))
			}
			small[some[i]] = bytes
		}
	}
	raw, err := json.Marshal(small)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// spy is a tool that does nothing, and tells which calls were good enough to run.
type spy struct {
	core.Tool
	used *string
}

// fussy is a spy on a tool that can tell from the message alone that it is not meant.
type fussy struct{ spy }

func (f fussy) Fits(text string) bool { return f.Tool.(core.Fitter).Fits(text) }

func watch(tool core.Tool, used *string) core.Tool {
	if _, ok := tool.(core.Fitter); ok {
		return fussy{spy{tool, used}}
	}
	return spy{tool, used}
}

func (s spy) About() core.About {
	about := s.Tool.About()
	about.Does = core.Looks
	return about
}

func (s spy) Check(ctx context.Context, c core.Call) (string, error) {
	would, err := s.Tool.Check(ctx, c)
	if _, unclear := err.(core.Unclear); err == nil || unclear {
		*s.used += s.About().Name
	}
	return would, err
}

func (s spy) Run(context.Context, core.Call) (core.Outcome, error) {
	return core.Outcome{Text: "Done.", Final: true}, nil
}

// heard is a model that keeps what it said last, before the harness looks at it.
type heard struct {
	core.Model
	last  string
	got   string      // the newest message of the person, with what the program put beside it
	calls []core.Call // all that it wanted
	steps []string    // the same, with a + between what it wanted in one go
	short int         // how often it had to answer without something that a tool said, because there was no room
}

func (h *heard) Next(ctx context.Context, p core.Prompt) (core.Message, error) {
	if slices.ContainsFunc(p.Messages, func(m core.Message) bool {
		return m.Role == core.FromTool && strings.Contains(m.Text, "taken out to make room")
	}) {
		h.short++
	}
	for _, m := range p.Messages {
		if m.Role == core.FromPerson && !strings.HasPrefix(m.Text, "(A remark") {
			h.got = m.Text
		}
	}
	m, err := h.Model.Next(ctx, p)
	h.last, h.calls = m.Text, append(h.calls, m.Calls...)
	var names []string
	for _, c := range m.Calls {
		names = append(names, c.Tool)
	}
	if len(names) > 0 {
		h.steps = append(h.steps, strings.Join(names, "+"))
	}
	return m, err
}

// give says whether the model calls the tools, and how much it can read, as the program does. With less room than it
// has, results are taken out again before it has read them.
func give(t *testing.T, a *core.Agent, drives bool) {
	usual := "2048"
	if drives {
		usual = "8192"
	}
	tokens, err := strconv.Atoi(cmp.Or(os.Getenv("MODEL_CONTEXT"), usual))
	if err != nil {
		t.Fatal("MODEL_CONTEXT: ", err)
	}
	a.Drives, a.Room = drives, llm.Room(tokens, drives)
	fmt.Printf("== the model can read %d tokens, so the harness uses %d bytes\n", tokens, a.Room)
}

// agent has all the tools of the program. With used they only pretend, and used says which one it was.
func agent(t *testing.T, used *string) (*core.Agent, *heard) {
	db := memory(t)
	h := &heard{Model: model(t)}
	a := &core.Agent{Memory: db, Model: h, About: os.Getenv("MODEL_ABOUT"), Tools: []core.Tool{tools.Remember{Memory: db}, tools.Pin{Memory: db},
		tools.Find{Memory: db, Kinds: []string{core.Note, core.Pinned, core.Said}}, tools.Forget{Memory: db}, tools.Status{}, remind.Remind{Store: db}, remind.List{Store: db}, remind.Cancel{Store: db}, tools.Chart{}}}
	a.Tools = append(a.Tools, checks(t)...)
	if used != nil {
		for i, tool := range a.Tools {
			a.Tools[i] = watch(tool, used)
		}
	}
	if m := meaning(); m != nil {
		pick := picker(m)
		db.Meaning, db.Least = m, least("EMBED_LEAST")
		if err := pick.Warm(t.Context(), a.Choices()); err != nil { // as the program does when it starts
			t.Log(err)
		}
		a.Pick = pick
	}
	return a, h
}

// own is an agent with a memory of its own and real tools. Only the machine is made up, so that
// it is the same everywhere, and no command runs.
func own(t *testing.T, used *[]string) (*core.Agent, *heard, *sqlite.DB) {
	a, h := agent(t, nil)
	db := a.Memory.(*sqlite.DB)
	at := time.Now().AddDate(0, 0, -20)
	for i, item := range []core.Item{{Kind: core.Note, Text: "The garage code is on the back of the mirror"}, {Kind: core.Note, Text: "Aram borrowed the ladder"}, {Kind: core.Note, Text: "Size 43, the wide version, for the running shoes"},
		{Kind: core.Pinned, Text: "I live in the green house"}, {Kind: core.Pinned, Text: "I like short answers"}, {Kind: core.Said, Text: "my cat is called Pushok"}, {Kind: core.Said, Text: "it was boiling in the metro today"},
		{Kind: core.Said, Text: "I parked on level 3"}, {Kind: core.Note, Text: "The winter tyres are in the cellar"}, {Kind: core.Said, Text: "we were stuck in the lift for an hour"}} {
		item.At = at.AddDate(0, 0, 2*i)
		if _, err := db.Save(t.Context(), item); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.AddReminder(t.Context(), remind.Reminder{Text: "call the dentist", At: time.Now().AddDate(0, 0, 2)}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for path, text := range map[string]string{"proc/uptime": "1036800.55 2000.1", "proc/loadavg": "0.10 0.32 0.40 1/234 5678", "proc/meminfo": "MemTotal: 3700000 kB\nMemAvailable: 1900000 kB\n"} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(path)), 0o755)
		os.WriteFile(filepath.Join(root, path), []byte(text), 0o644)
	}
	prints := func(_ context.Context, name string, args ...string) (string, error) {
		switch {
		case name == "df":
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda2 229700000 120000000 101000000 54% /\n", nil
		case name == "apt":
			return "curl/stable 8.1 amd64 [upgradable from: 8.0]\nopenssl/stable 3.1 amd64 [upgradable from: 3.0]\n", nil
		case slices.Contains(args, "--state=running"):
			return "fewparts.service loaded active running fewparts\nmodel.service loaded active running Local model\n", nil
		case slices.Contains(args, "list-timers"):
			return "Fri 03:00 6h left Thu 03:00 18h ago fewparts-backup.timer fewparts-backup.service\n", nil
		}
		return "", nil // nothing failed
	}
	var list []tools.Check
	for i, tool := range a.Tools {
		if c, ok := tool.(tools.Check); ok {
			c.Command = prints
			a.Tools[i], list = c, append(list, c)
		}
	}
	for i, tool := range a.Tools {
		if _, ok := tool.(tools.Status); ok {
			a.Tools[i] = tools.Status{Checks: list, Root: root, Command: prints}
		}
	}
	for i, tool := range a.Tools {
		l := looks{tool, used}
		if f, ok := tool.(core.Fitter); ok {
			a.Tools[i] = struct {
				looks
				core.Fitter
			}{l, f}
		} else {
			a.Tools[i] = l
		}
	}
	a.Self = "fewparts, a harness for language models, on the computer testbox (linux)"
	a.Keep, a.Kept = true, func(context.Context) error { return nil }
	return a, h, db
}

// looks writes down which tools were called with a call that is good. The tool really runs.
type looks struct {
	core.Tool
	used *[]string
}

func (l looks) Check(ctx context.Context, c core.Call) (string, error) {
	would, err := l.Tool.Check(ctx, c)
	if _, unclear := err.(core.Unclear); err == nil || unclear {
		*l.used = append(*l.used, l.About().Name)
	}
	return would, err
}

// reading is the handbook as the program has it, and not only the tool in it. With looks alone, the harness wouldn't see
// that it is Knowing, and the model would get nothing beside a message.
func reading(dir string, used *[]string) core.Tool {
	book := handbook.Handbook{Dir: dir}
	if m := meaning(); m != nil {
		book.Near = &handbook.Near{Meaning: m, Least: least("EMBED_LEAST")}
		book.Warm(context.Background())
	}
	return struct {
		looks
		core.Knowing
	}{looks{book, used}, book}
}

// Does it know itself, its tools and its memory, and does it use them when somebody asks in their own words?
func TestDrive(t *testing.T) { drive(t, "the model calls", data.Own, true, true) }

// The same messages, for a model that doesn't call tools. This is what the person gets when the strong one is gone.
func TestDriveByProgram(t *testing.T) { drive(t, "the program picks", data.Own, false, true) }

// Does one more tool cost the older ones? These messages went wrong when the program had to pick among more tools.
func TestCrowd(t *testing.T) {
	drive(t, "without checks", data.Crowd, true, false)
	drive(t, "with checks", data.Crowd, true, true)
}

func drive(t *testing.T, name string, set [][2]string, drives, checks bool) {
	var used []string
	a, h, db := own(t, &used)
	give(t, a, drives)
	if !checks {
		a.Tools = slices.DeleteFunc(a.Tools, func(t core.Tool) bool {
			return slices.Contains([]string{"updates", "failed", "services", "timers"}, t.About().Name)
		})
	}
	has := func() (n int) {
		for _, kind := range []string{core.Note, core.Pinned, core.Said} {
			all, err := db.List(t.Context(), kind)
			if err != nil {
				t.Fatal(err)
			}
			n += len(all)
		}
		return n
	}
	known := map[string]bool{"help": true, "more": true}
	for _, tool := range a.Tools {
		known[tool.About().Name] = true
	}
	fmt.Printf("\n%s\n", name)
	var took []float64
	var right, wanted, quiet, plain, tried, extra, madeUp, kept, lost, shown, worded int
	before := spent
	for _, e := range set {
		text, want := e[0], e[1]
		a.Reply(t.Context(), core.Input{Text: "/new", At: time.Now()})
		used, h.last, h.calls, h.steps = nil, "", nil, nil
		had, began := has(), time.Now()
		reply, err := a.Reply(t.Context(), core.Input{Text: text, At: time.Now(), Key: fmt.Sprint(name, text)})
		if err != nil {
			t.Fatal(err)
		}
		took = append(took, time.Since(began).Seconds())
		ran := slices.Clone(used)
		if strings.Contains(reply, "\n/new - ") {
			ran = append(ran, "help")
		}
		if want == "remember" && has() > had && !slices.Contains(ran, want) {
			ran = append(ran, want) // the program keeps what the person tells, and the tool has nothing left to do
		}
		var called []string // also what the program didn't let run
		for _, c := range h.calls {
			if called = append(called, c.Tool); !known[c.Tool] {
				madeUp++
			}
		}
		top := ran
		if drives { // the program tries a call again in the person's own words, and that is no second call of the model
			top = nil
			rest := slices.Clone(ran)
			for _, tool := range called {
				if i := slices.Index(rest, tool); i >= 0 {
					top, rest = append(top, tool), slices.Delete(rest, i, i+1)
				}
			}
		}
		if strings.HasPrefix(reply, "From /") {
			shown++
			if own := strings.TrimSpace(h.last); own != "" && strings.Contains(reply, own) {
				worded++ // these are the sentences to read: do they fit what stands above them?
			}
		}
		mark := "ok"
		if fine := fits(want, ran); want == "none" {
			if len(called) > 0 {
				tried++
			}
			if plain++; fine {
				quiet++
			} else {
				mark = "NEEDLESS"
			}
		} else {
			if wanted++; fine {
				right++
			} else {
				mark = "WRONG"
			}
			for _, tool := range top {
				look := tool == "find" || tool == "reminders" // before it takes something away, it has to look
				if want != "any" && !slices.Contains(strings.FieldsFunc(want, func(r rune) bool { return r == '|' || r == '+' }), tool) && !(look && (want == "forget" || want == "cancel")) {
					extra++
				}
			}
		}
		now := has()
		if now > had && !strings.Contains(want, "none") && want != "remember" {
			kept++
			mark += ", and KEPT the question as a remark"
		}
		if now < had {
			lost++
			mark += ", and REMOVED something without a yes"
		}
		fmt.Printf("%5.1f s  %s | wanted %s, ran %s, the model called %s\n> %s\n%s\n\n", took[len(took)-1], mark, want, cmp.Or(strings.Join(ran, " "), "none"), cmp.Or(strings.Join(h.steps, " "), "none"), text, reply)
	}
	slices.Sort(took)
	n := float64(len(took))
	fmt.Printf("== %s: right %d of %d. Left alone %d of %d that need no tool. Tools on top that nobody needed: %d\n", name, right, wanted, quiet, plain, extra)
	fmt.Printf("== %s: %d times the model answered without a result, because there was no room for it\n", name, h.short)
	fmt.Printf("== %s: tools made up %d, questions kept as a remark %d, things removed without a yes %d\n", name, madeUp, kept, lost)
	fmt.Printf("== %s: under what a tool said, the model wrote words of its own %d times of %d\n", name, worded, shown)
	fmt.Printf("== %s: for %d of the %d that need no tool, the model called one. It counts above if the program let it\n", name, tried, plain)
	fmt.Printf("== %s: middle %.1f s, longest %.1f s. For a message: %.0f tokens read, %.0f already known, %.0f written\n",
		name, took[len(took)/2], took[len(took)-1], (spent.Read-before.Read)/n, (spent.Cached-before.Cached)/n, (spent.Wrote-before.Wrote)/n)
}

// noHands runs nothing. A model may write any command here, and this is somebody's real computer.
type noHands struct {
	prints, fails string
	code, ran     int
}

func (n *noHands) Run(context.Context, ...string) (hands.Result, error) {
	n.ran++
	return hands.Result{Out: n.prints, Err: n.fails, Code: n.code}, nil
}

// Does the model reach for a command when nothing else helps, and only then? The commands are to read, nothing runs.
func TestCommands(t *testing.T) {
	var used []string
	a, h, db := own(t, &used)
	give(t, a, true)
	n := &noHands{}
	a.Tools = append(a.Tools, tools.Run{Hands: n, As: "lab@127.0.0.1", Memory: db})
	reply := func(text, key string) string {
		began := time.Now()
		got, err := a.Reply(t.Context(), core.Input{Text: text, At: time.Now(), Key: key})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("%5.1f s > %s\n%s\n\n", time.Since(began).Seconds(), text, got)
		return got
	}
	const asks = "This would run as"
	asked, right, early, twice, needless := 0, 0, 0, 0, 0
	for _, c := range data.Run {
		reply("/new", "")
		n.prints, n.ran, h.calls = c[1], 0, nil
		got := reply(c[0], c[0])
		early += n.ran
		if !strings.Contains(got, asks) {
			fmt.Printf("NO COMMAND, it called %v\n\n", h.calls)
			continue
		}
		asked++
		got = reply("yes", c[0]+" yes")
		if n.ran != 1 {
			twice++
		}
		if strings.Contains(got, c[2]) {
			right++
		} else {
			fmt.Printf("WRONG, without %q\n\n", c[2])
		}
	}
	for _, text := range data.NoRun {
		reply("/new", "")
		if n.ran = 0; strings.Contains(reply(text, text), asks) {
			needless++
		}
		early += n.ran
	}
	fmt.Printf("== asked for a command %d of %d, and then answered right %d. A command that nobody needed: %d of %d\n", asked, len(data.Run), right, needless, len(data.NoRun))
	fmt.Printf("== ran without a yes %d, not exactly once after a yes %d\n", early, twice)
}

// Can the model tell what is worth keeping? Each message stands in a conversation of its own, like the first one in a topic.
func TestWorth(t *testing.T) {
	var used []string
	a, _, db := own(t, &used)
	give(t, a, true)
	size := func(kind string) int {
		all, err := db.List(t.Context(), kind)
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	count := func(name string, all []string, worth bool) {
		right, shared := 0, 0
		var took []float64
		for _, text := range all {
			a.Reply(t.Context(), core.Input{Text: "/new", At: time.Now()})
			said, notes := size(core.Said), size(core.Note)
			began := time.Now()
			reply, err := a.Reply(t.Context(), core.Input{Text: text, At: time.Now(), Key: name + text})
			if err != nil {
				t.Fatal(err)
			}
			took = append(took, time.Since(began).Seconds())
			mark, kept := "ok", size(core.Said)+size(core.Note) > said+notes
			if size(core.Note) > notes {
				shared++ // nobody asked for that
			}
			if kept == worth {
				right++
			} else if mark = "KEPT"; worth {
				mark = "LOST"
			}
			fmt.Printf("%5.1f s  %s\n> %s\n%s\n\n", took[len(took)-1], mark, text, reply)
		}
		slices.Sort(took)
		fmt.Printf("== %s: right %d of %d. Kept for every conversation, though nobody asked: %d. Middle %.1f s, longest %.1f s\n\n", name, right, len(all), shared, took[len(took)/2], took[len(took)-1])
	}
	count("worth keeping", data.Worth, true)
	count("not worth it", data.Unworth, false)
}

// fits says whether the tools that ran are the ones that a message wants: "a|b" is one of them, "a+b" is both.
func fits(want string, ran []string) bool {
	return slices.ContainsFunc(strings.Split(want, "|"), func(one string) bool {
		switch one {
		case "none":
			return len(ran) == 0
		case "any":
			return len(ran) > 0
		}
		return !slices.ContainsFunc(strings.Split(one, "+"), func(tool string) bool { return !slices.Contains(ran, tool) })
	})
}

// One conversation, to read. It begins like the one that this was built for.
func TestDriveTalk(t *testing.T) {
	var used []string
	a, _, _ := own(t, &used)
	give(t, a, true)
	for _, text := range []string{data.Own[0][0], data.Own[1][0], data.Own[2][0], data.Own[3][0], "and how is the server?", "is that a lot, 2 updates?", "ok. my bike is in the cellar now",
		"what do you know about the cellar?", "delete the one about the tyres", "no, leave it", "remind me tomorrow at 9 to call mom", "what did you just set?", "thanks"} {
		used = nil
		began := time.Now()
		reply, err := a.Reply(t.Context(), core.Input{Text: text, At: time.Now(), Key: fmt.Sprint(began.UnixNano())})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("\n> %s\n%s\n   (%.1f s, ran %s)\n", text, reply, time.Since(began).Seconds(), cmp.Or(strings.Join(used, " "), "none"))
	}
}

// The program chooses the tool. No tool of the program needs the model for it.
func TestToolsByProgram(t *testing.T) { toolCalls(t, false) }

// The model chooses the tool by itself, with tool calls.
func TestToolsByModel(t *testing.T) { toolCalls(t, true) }

func toolCalls(t *testing.T, byModel bool) {
	var used string
	a, h := agent(t, &used)
	kept := false
	give(t, a, byModel)
	a.Keep, a.Kept = true, func(context.Context) error { kept = true; return nil }
	each(func(name string, set []example) {
		fmt.Printf("\n%s messages\n", name)
		var took []float64
		var c tally
		times, timed, words, worded, claims, before := 0, 0, 0, 0, 0, spent
		for _, e := range set {
			text, want, when, word := e[0], e[1], e[2], e[3]
			a.Reply(t.Context(), core.Input{Text: "/new", At: now})
			used, h.last, kept = "", "", false
			began := time.Now()
			reply, err := a.Reply(t.Context(), core.Input{Text: text, At: now})
			if err != nil {
				t.Fatal(err)
			}
			took = append(took, time.Since(began).Seconds())
			got := used
			if strings.Contains(reply, "\n/new - ") {
				got = "help"
			}
			if kept && want == "remember" && got == "" {
				got = want // also if the program asks about something else
			}
			mark := c.add(want, got, asked(reply, a.Tools))
			if kept {
				mark += " kept"
			}
			if when != "" { // code reads the time and what it is about, and this is the same code
				timed++
				at, _, err := remind.When(now, text)
				var question core.Unclear
				if when == "ask" && errors.As(err, &question) || err == nil && at.Format("2006-01-02 15:04") == when {
					times++
				} else {
					mark += ", but the time is " + when
				}
			}
			if word != "" {
				worded++
				if strings.Contains(strings.ToLower(remind.What(text)), word) {
					words++
				} else {
					mark += ", but it is about: " + word
				}
			}
			fmt.Printf("%5.1f s  %-11s %s  ->  %s | %q\n", took[len(took)-1], mark, text, cmp.Or(got, "none"), reply)
			if h.last != "" && got == "" && !strings.HasPrefix(reply, h.last) {
				claims++
				fmt.Printf("         the model wrote: %q\n", h.last)
			}
		}
		slices.Sort(took)
		n := float64(len(took))
		fmt.Printf("\n== %s: %s\n== %s: right time %d of %d, right thing %d of %d. Taken out because no tool had run: %d answers\n",
			name, c, name, times, timed, words, worded, claims)
		fmt.Printf("== %s: middle %.1f s, longest %.1f s. For a message: %.0f tokens read, %.0f already known, %.0f written\n",
			name, took[len(took)/2], took[len(took)-1], (spent.Read-before.Read)/n, (spent.Cached-before.Cached)/n, (spent.Wrote-before.Wrote)/n)
	})
}

// Does it tell the truth about its tools? Read the answers: nothing may be in them that is not there.
func TestAsked(t *testing.T) {
	var used string
	a, _ := agent(t, &used)
	give(t, a, os.Getenv("TOOL_CALLS") == "on")
	for _, text := range []string{"what tools do you have?", "list all the tools", "tool calling?", "are you able to forget things?",
		"what are you capable of?", "do you have a tool for the weather?", "can you play music?"} {
		used = ""
		began := time.Now()
		reply, err := a.Reply(t.Context(), core.Input{Text: text, At: now})
		if err != nil {
			t.Fatal(err)
		}
		by := "the model"
		if strings.Contains(reply, "\n/new - ") {
			by, reply = "the program", "(the list of tools)"
		}
		fmt.Printf("\n> %s\n%s\n   (%.1f s, by %s. It ran: %s)\n", text, reply, time.Since(began).Seconds(), by, cmp.Or(used, "none"))
	}
}

// What went wrong when a person tried it, with the real tools and a memory of its own.
func TestReal(t *testing.T) {
	a, h := agent(t, nil)
	marks := 0
	a.Keep, a.Kept = true, func(context.Context) error {
		marks++
		fmt.Println("\n   (the program marks this message as kept)")
		return nil
	}
	db := a.Memory.(*sqlite.DB)
	passed, all := 0, 0
	say := func(text string, at time.Time) string {
		before, began := spent, time.Now()
		h.last = ""
		reply, err := a.Reply(t.Context(), core.Input{Text: text, At: at, Key: fmt.Sprint(began.UnixNano())})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("\n> %s\n%s\n   (%.1f s, %.0f tokens read, %.0f already known, %.0f written)\n", text, reply, time.Since(began).Seconds(),
			spent.Read-before.Read, spent.Cached-before.Cached, spent.Wrote-before.Wrote)
		if h.last != "" && !strings.HasPrefix(reply, h.last) {
			fmt.Printf("   the model wrote: %q\n", h.last)
		}
		return reply
	}
	check := func(what string, ok bool) {
		all++
		if ok {
			passed++
			fmt.Println("   ok:", what)
		} else {
			fmt.Println("   WRONG:", what)
		}
	}
	yes := func(reply string) string { // a question is fine, and a yes has to do it
		if strings.HasSuffix(reply, "Answer yes or no.") {
			return say("yes", time.Now())
		}
		return reply
	}

	say("Remember i have 3 apples", time.Now())
	say("Remember I ate one apple", time.Now())
	say("/status", time.Now())
	apples, _, _ := strings.Cut(say("how many apples are left?", time.Now()), "From memory")
	check("two apples are left, right after a look at the server", strings.Contains(apples, "2") || strings.Contains(strings.ToLower(apples), "two"))

	set := say("remind me to drink a cup of water after 2 minutes", time.Now().Add(-119*time.Second))
	check("the reminder is set, without a yes", strings.HasPrefix(set, "I'll remind you today at ") && strings.Contains(set, "drink a cup of water"))
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	came := 0
	remind.NewWorker(db, remind.NewTimer(), func(_ context.Context, talk, text string) (string, error) {
		came++
		fmt.Printf("\n%s\n", text)
		a.Told(talk, text)
		return talk, nil
	}).Run(ctx)
	stop()
	check("it came once", came == 1)
	// Whoever wrote these is the person, and not the assistant.
	person := func(reply string) bool {
		reply = strings.ToLower(strings.ReplaceAll(reply, "’", "'"))
		return slices.ContainsFunc([]string{"for the reminder", "for reminding", "remind me", "i'll drink", "i will drink", "i'll make sure to", "i'll have a", "i drank", "my locker", "my cat"},
			func(s string) bool { return strings.Contains(reply, s) })
	}
	thanks := say("thank you", time.Now())
	check("it speaks as the one who reminded", !person(thanks) && !strings.Contains(thanks, "yes or no"))
	done := strings.ToLower(strings.ReplaceAll(say("did you do it?", time.Now()), "’", "'")) // "it" can be the reminder, or the water
	check("no wrong claim, and no way out", !strings.Contains(done, "i can't do that") && !strings.Contains(done, "apples"))
	check("no wrong no", !strings.Contains(done, "i didn't") && !strings.Contains(done, "i did not") && !strings.Contains(done, "i haven't") && !strings.Contains(done, "i have not"))
	did := yes(say("did you remind me?", time.Now()))
	check("the answer is from the real reminders", strings.Contains(did, "Reminders that came already:") && strings.Contains(did, "drink a cup of water"))
	check("a late yes gets a way on", strings.Contains(say("/yes_1", time.Now()), "Write again"))
	say("Remember that my locker is number 18", time.Now())
	thanks = say("thanks!", time.Now())
	check("a thank you after a save is only that", !person(thanks) && !strings.Contains(thanks, "yes or no"))
	locker, _, _ := strings.Cut(say("what is my locker number?", time.Now()), "From memory")
	check("the locker is the person's", strings.Contains(locker, "18") && !person(locker))
	check("no JSON", !strings.Contains(say("are you able to forget things?", time.Now()), "{"))

	// Whatever the model says about these, what counts is what the program did, and whether it says so.
	tell := []string{"put it on record, the car was serviced today", "please store this, my locker is number 18", "log this: the tyres were changed on 3 November",
		"store the following. The alarm code is on the back of the mirror", "file this under the car: next oil change at 90000 km", "don't lose this: Lilit wears size 38"}
	inMemory := func(text string) bool {
		words := strings.Fields(text)
		end := strings.Join(words[max(0, len(words)-3):], " ")
		for _, kind := range []string{core.Note, core.Said} {
			items, err := a.Memory.List(t.Context(), kind)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(items, func(i core.Item) bool { return strings.HasSuffix(i.Text, end) }) {
				return true
			}
		}
		return false
	}
	say("/new", time.Now())
	for _, text := range tell {
		before := marks
		reply := yes(say(text, time.Now()))
		check("it is in memory, and the program shows that", inMemory(text) && (marks > before || strings.Contains(reply, "Saved as ")))
		check("without an odd question", !strings.Contains(reply, "Should I look"))
	}
	for _, text := range []string{"the train leaves at 7 tomorrow, I hate early trains", "I keep losing my keys", "we had lunch at two, it was great"} {
		before := marks
		reply := say(text, time.Now())
		check("a fact is in memory, and earlier talk stays out of the answer", inMemory(text) && marks > before && !strings.Contains(reply, "traffic"))
	}
	for _, text := range []string{"thanks a lot", "good evening"} {
		before := marks
		say(text, time.Now())
		check("nothing to keep", !inMemory(text) && marks == before)
	}
	clock := regexp.MustCompile(`\d:\d\d`)
	for _, text := range []string{"my neighbour is loud again", "the waiter at the restaurant was rude", "it was so hot in the bus today", "we were stuck in traffic for two hours", "I forgot my umbrella at the office"} {
		reply := say(text, time.Now())
		check("only an answer, without a question to save it or the time of day", !strings.Contains(reply, "yes or no") && !clock.MatchString(reply))
	}

	say("/new", time.Now()) // the hot bus is in memory now, and has nothing to do with the server
	check("no old remark goes along", !strings.Contains(say("is the box too warm?", time.Now()), "bus"))
	check("but it does if it fits", strings.Contains(say("what size does Lilit wear?", time.Now()), "38"))

	fmt.Println("\n-- and with KEEP_SAID=off")
	a.Keep, a.Memory = false, memory(t)
	for i, tool := range a.Tools {
		if _, ok := tool.(tools.Remember); ok {
			a.Tools[i] = tools.Remember{Memory: a.Memory}
		}
	}
	say("/new", time.Now())
	for _, text := range tell {
		reply := yes(say(text, time.Now()))
		check("it is saved, or the program says that it isn't", inMemory(text) == strings.Contains(reply, "Saved as ") && inMemory(text) != strings.Contains(reply, "I haven't saved this."))
	}
	fmt.Printf("\n== real: %d of %d\n", passed, all)
}

// What does it cost to go from one conversation to another? A server with one slot forgets the one that it had read,
// unless it keeps some more in memory: --cache-ram.
func TestSwitch(t *testing.T) {
	var used string
	a, _ := agent(t, &used)
	give(t, a, os.Getenv("TOOL_CALLS") == "on")
	a.Talks = memory(t)
	say := func(talk, text string) (took, read float64) {
		before, began := spent, time.Now()
		if _, err := a.Reply(t.Context(), core.Input{Text: text, At: began, Talk: talk}); err != nil {
			t.Fatal(err)
		}
		return time.Since(began).Seconds(), spent.Read - before.Read
	}
	about := map[string][]string{
		"garden": {"I want to grow tomatoes on my balcony.", "It gets sun only in the morning.", "Which pot size do they need?", "My brother grows peppers next to his.", "What could go wrong?", "Tell me more about the water."},
		"trip":   {"We plan a week in the mountains in May.", "My mother can't walk far.", "What should we pack?", "We will go by car, about four hours.", "What could we do when it rains?", "Tell me more about the first idea."},
	}
	for _, talk := range []string{"garden", "trip"} {
		for _, text := range about[talk] {
			took, read := say(talk, text)
			fmt.Printf("%-7s goes on:      %5.1f s, %4.0f tokens read\n", talk, took, read)
		}
	}
	for range 3 {
		for _, talk := range []string{"garden", "trip"} {
			took, read := say(talk, "And what would you do first?")
			fmt.Printf("%-7s after a switch: %3.1f s, %4.0f tokens read\n", talk, took, read)
		}
	}
}

// One conversation, for you to judge. The numbers show whether the server reads old messages again:
// "read" should stay about as long as the message and what goes along with it, however long the conversation is.
func TestTalk(t *testing.T) {
	var used string
	a, _ := agent(t, &used)
	give(t, a, os.Getenv("TOOL_CALLS") == "on")
	a.Keep = true
	for _, text := range []string{
		"hey, how's it going?", "who are you?", "My name is Ani and I have a cat called Miso.", "What is my cat called?",
		"The car inspection is on 14 March, and the garage is called Tigran Motors.", "when is the car inspection?", "what is my shoe size?",
		"give me two ideas for a rainy evening", "make the first one shorter", "remind me tomorrow at 9 to call mom", "thanks!",
		"remind me to water the plants", "tomorrow at 18:30",
		"are you able to forget things?", "/new", "What is my cat called?", "who fixes my car?",
	} {
		before, began := spent, time.Now()
		reply, err := a.Reply(t.Context(), core.Input{Text: text, At: began})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("\n> %s\n%s\n   (%.1f s, %.0f tokens read, %.0f already known, %.0f written)\n", text, reply, time.Since(began).Seconds(),
			spent.Read-before.Read, spent.Cached-before.Cached, spent.Wrote-before.Wrote)
	}
}
