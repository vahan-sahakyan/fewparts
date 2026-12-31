// Package measure tells you how good your models are at this job, on your machine:
//
//	MODEL_URL=http://127.0.0.1:8081/v1 EMBED_URL=http://127.0.0.1:8082/v1 go test -v -count=1 -timeout 60m ./measure
//
// Without the addresses it does nothing. It uses made-up texts and never opens your memory.
// Pick one part with -run Find, -run Pick, -run ToolsByProgram, -run ToolsByModel, -run Asked or -run Talk.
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
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/llm"
	"github.com/vahan-sahakyan/fewparts/sqlite"
	"github.com/vahan-sahakyan/fewparts/tools"
)

//go:embed messages.json
var raw []byte

var data struct {
	Notes   []string
	Find    [][3]any  // a message, the number of its note, and whether it uses the words of the note
	Nothing []string  // messages that no note fits
	Tools   []example // the fixes were made with these in sight
	Fresh   []example // and never with these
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

func model(t *testing.T) core.Model {
	url := os.Getenv("MODEL_URL")
	if url == "" {
		t.Skip("MODEL_URL is not set")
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
	return 0.5
}

var steps = []float64{0.2, 0.25, 0.3, 0.35, 0.4, 0.45, 0.5, 0.55, 0.6, 0.65, 0.7, 0.75, 0.8, 0.85}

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

// Does the meaning of a message lead to its tool? This needs no chat model.
// One line for each EMBED_LEAST_TOOL and EMBED_MARGIN, and then every message with the ones you set.
func TestPick(t *testing.T) {
	m := meaning()
	if m == nil {
		t.Skip("EMBED_URL is not set")
	}
	all := (&core.Agent{Tools: []core.Tool{tools.Remember{}, tools.Status{}, tools.Remind{}}}).Choices()
	pick := &core.ByMeaning{Meaning: m, Least: -1, Margin: -2} // always the nearest one, to look at how near it is
	began := time.Now()
	for pick.Warm(t.Context(), all) != nil { // a slow server needs more than one try
		if time.Since(began) > 5*time.Minute {
			t.Fatal("the server gives no vectors")
		}
	}
	fmt.Printf("the examples got their vectors in %.1f s\n", time.Since(began).Seconds())
	type guess struct {
		example
		got         string
		near, other float64
	}
	look := func(set []example) (guesses []guess) {
		for _, e := range set {
			got, near, other, err := pick.Nearest(t.Context(), e[0], all)
			if err != nil {
				t.Fatal(err)
			}
			g := guess{example: e, near: near, other: other}
			if got != nil {
				g.got = got.About().Name
			}
			guesses = append(guesses, g)
		}
		return guesses
	}
	var questions []example // about notes, which need no tool
	for _, f := range data.Find {
		questions = append(questions, example{f[0].(string)})
	}
	leastTool, leastMargin := least("EMBED_LEAST_TOOL", "EMBED_LEAST"), 0.0
	if n, err := strconv.ParseFloat(os.Getenv("EMBED_MARGIN"), 64); err == nil {
		leastMargin = n
	}
	score := func(set []guess, least, margin float64, details bool) string {
		right, wanted, wrong, alarms, plain := 0, 0, 0, 0, 0
		for _, g := range set {
			got := g.got
			if g.near < least || g.near <= g.other+margin {
				got = ""
			}
			mark := "ok"
			switch {
			case g.example[1] == "":
				if plain++; got != "" {
					alarms++
					mark = "WRONG"
				}
			case got == g.example[1]:
				right++
				wanted++
			default:
				if wanted++; got != "" {
					wrong++
				}
				mark = "WRONG"
			}
			if details {
				fmt.Printf("%-5s %-8s wanted %-8s | nearest %-8s %.3f, for no tool %.3f | %s\n", mark, cmp.Or(got, "none"), cmp.Or(g.example[1], "none"), g.got, g.near, g.other, g.example[0])
			}
		}
		return fmt.Sprintf("right %2d of %d, another one %d, not asked for %d of %d", right, wanted, wrong, alarms, plain)
	}
	known, fresh := append(look(data.Tools), look(questions)...), look(data.Fresh)
	for _, l := range []float64{0.25, 0.3, 0.35, 0.4, 0.45, 0.5} {
		for _, margin := range []float64{0, 0.03, 0.06, 0.1} {
			fmt.Printf("least %.2f margin %.2f  known: %s.  fresh: %s\n", l, margin, score(known, l, margin, false), score(fresh, l, margin, false))
		}
	}
	fmt.Printf("\nEvery message at least %.2f, margin %.2f\n", leastTool, leastMargin)
	fmt.Println("== known: " + score(known, leastTool, leastMargin, true))
	fmt.Println("== fresh: " + score(fresh, leastTool, leastMargin, true))
}

// spy is a tool that does nothing, and tells which calls were good enough to run.
type spy struct {
	core.Tool
	used *string
}

func (s spy) About() core.About {
	about := s.Tool.About()
	about.Asks = false
	return about
}

func (s spy) Fits(text string) bool {
	f, ok := s.Tool.(core.Fitter)
	return !ok || f.Fits(text)
}

func (s spy) Check(ctx context.Context, c core.Call) (string, error) {
	would, err := s.Tool.Check(ctx, c)
	if _, unclear := err.(core.Unclear); err == nil || unclear {
		*s.used += strings.TrimSpace(s.About().Name + " " + string(c.Args))
	}
	return would, err
}

func (s spy) Run(context.Context, core.Call) (core.Outcome, error) {
	return core.Outcome{Text: "Done.", Final: true}, nil
}

func agent(t *testing.T, used *string) *core.Agent {
	db := memory(t)
	a := &core.Agent{Memory: db, Model: model(t), About: os.Getenv("MODEL_ABOUT"),
		Tools: []core.Tool{spy{tools.Remember{Memory: db}, used}, spy{tools.Pin{Memory: db}, used}, spy{tools.Find{Memory: db}, used},
			spy{tools.Forget{Memory: db}, used}, spy{tools.Status{}, used}, spy{tools.Remind{Memory: db}, used}, spy{tools.Reminders{Memory: db}, used}}}
	if m := meaning(); m != nil {
		margin, _ := strconv.ParseFloat(os.Getenv("EMBED_MARGIN"), 64)
		pick := &core.ByMeaning{Meaning: m, Least: least("EMBED_LEAST_TOOL", "EMBED_LEAST"), Margin: margin}
		if err := pick.Warm(t.Context(), a.Choices()); err != nil { // as the program does when it starts
			t.Log(err)
		}
		a.Pick = pick
	}
	return a
}

// The program chooses the tool, and the model fills in the form.
func TestToolsByProgram(t *testing.T) { toolCalls(t, false) }

// The model chooses the tool by itself, with tool calls.
func TestToolsByModel(t *testing.T) { toolCalls(t, true) }

func toolCalls(t *testing.T, byModel bool) {
	var used string
	a := agent(t, &used)
	a.Calls = byModel
	each(func(name string, set []example) {
		fmt.Printf("\n%s messages\n", name)
		var took []float64
		right, all := map[string]int{}, map[string]int{}
		times, timed, words, worded, before := 0, 0, 0, 0, spent
		for _, e := range set {
			text, want, when, word := e[0], cmp.Or(e[1], "none"), e[2], e[3]
			a.Reply(t.Context(), core.Input{Text: "/new", At: now})
			used = ""
			began := time.Now()
			reply, err := a.Reply(t.Context(), core.Input{Text: text, At: now})
			if err != nil {
				t.Fatal(err)
			}
			took = append(took, time.Since(began).Seconds())
			got, args, _ := strings.Cut(cmp.Or(used, "none"), " ")
			all[want]++
			mark := "ok"
			if want == "help" && strings.Contains(reply, "\n/new - ") {
				got = "help"
			}
			if got == want {
				right[want]++
			} else {
				mark = "WRONG"
			}
			if when != "" { // the program reads the time, so this counts only messages that got to the tool
				timed++
				at, err := tools.When(now, text)
				var question core.Unclear
				if got == want && (when == "ask" && errors.As(err, &question) || err == nil && at.Format("2006-01-02 15:04") == when) {
					times++
				} else {
					mark = "WRONG, the time is " + when
				}
			}
			if word != "" {
				worded++
				if got == want && strings.Contains(strings.ToLower(args), word) {
					words++
				} else if mark == "ok" {
					mark = "WRONG, it is about: " + word
				}
			}
			fmt.Printf("%5.1f s  %-5s %s  ->  %s %s  | %.90q\n", took[len(took)-1], mark, text, got, args, reply)
		}
		slices.Sort(took)
		n := float64(len(took))
		fmt.Printf("\n== %s: right tool: remember %d of %d, status %d of %d, remind %d of %d, the list of tools %d of %d. No tool when none is needed: %d of %d. Right time: %d of %d. Right thing: %d of %d\n",
			name, right["remember"], all["remember"], right["status"], all["status"], right["remind"], all["remind"], right["help"], all["help"], right["none"], all["none"], times, timed, words, worded)
		fmt.Printf("== %s: middle %.1f s, longest %.1f s. For a message: %.0f tokens read, %.0f already known, %.0f written\n",
			name, took[len(took)/2], took[len(took)-1], (spent.Read-before.Read)/n, (spent.Cached-before.Cached)/n, (spent.Wrote-before.Wrote)/n)
	})
}

// Does it tell the truth about its tools? Read the answers: nothing may be in them that is not there.
func TestAsked(t *testing.T) {
	var used string
	a := agent(t, &used)
	a.Calls = os.Getenv("TOOL_CALLS") == "on"
	for _, text := range []string{"what tools do you have?", "list all the tools", "tool calling?", "are you able to forget things?",
		"what are you capable of?", "do you have a tool for the weather?", "can you play music?"} {
		used = ""
		began := time.Now()
		reply, err := a.Reply(t.Context(), core.Input{Text: text, At: now})
		if err != nil {
			t.Fatal(err)
		}
		var named []string
		for _, tool := range a.Tools {
			if name := tool.About().Name; strings.Contains(strings.ToLower(reply), name) {
				named = append(named, name)
			}
		}
		by := "the model"
		if strings.Contains(reply, "\n/new - ") {
			by = "the program, from the list"
		}
		fmt.Printf("\n> %s\n%s\n   (%.1f s, by %s. It names %d of %d tools: %s. It ran: %s)\n", text, reply, time.Since(began).Seconds(),
			by, len(named), len(a.Tools), strings.Join(named, ", "), cmp.Or(used, "none"))
	}
}

// One conversation, for you to judge. The numbers show whether the server reads old messages again:
// "read" should stay about as long as the message and what goes along with it, however long the conversation is.
func TestTalk(t *testing.T) {
	var used string
	a := agent(t, &used)
	a.Calls = os.Getenv("TOOL_CALLS") == "on"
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
