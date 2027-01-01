package core_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestChartWords(t *testing.T) {
	c := Chart{Title: "Power", Unit: "kWh", Names: []string{"2025", "2026"}, Rows: []Row{{"May", []float64{1284, -0.5}}}}
	if got := c.Words(); got != "Power (kWh)\nMay: 2025 1,284, 2026 -0.5" {
		t.Errorf("got %q", got)
	}
	for v, want := range map[float64]string{0: "0", 999: "999", -1000: "-1,000", 1234567.25: "1,234,567.25"} {
		if got := Number(v); got != want {
			t.Errorf("%v: got %q", v, got)
		}
	}
}

// A tool gets what the model didn't write itself, and nothing else. What the person sees of a chart has no words for it.
func TestSeen(t *testing.T) {
	memory := &coretest.FakeMemory{}
	memory.Save(t.Context(), Item{Kind: Note, Text: "the lamp has 40 watts", At: time.Now()})
	memory.Save(t.Context(), Item{Kind: Pinned, Text: "I have 3 lamps", At: time.Now()})
	look := &tool{about: About{Name: "look", What: "Look.", Does: Looks, Args: json.RawMessage(`{"type":"object","properties":{"at":{"type":"string"}}}`)}, says: Outcome{Text: "11 bulbs"}}
	show := &tool{about: About{Name: "show", What: "Show.", Does: Looks, Args: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`)},
		says: Outcome{Text: "Shown 99.", Chart: &Chart{Title: "Lamps", Names: []string{""}, Rows: []Row{{"a", []float64{1}}}}}}
	var saw Prompt
	a := &Agent{Memory: memory, Tools: []Tool{look, show}, Drives: true, Model: driver(t, &saw,
		calls("look", `{"at":"shelf 12"}`), calls("show", `{"n":1}`), calls("show", `{"n":2}`), text("I think 50."), calls("show", `{"n":3}`), text("Here."))}
	got := take(t, a, Choice{Text: "what does the lamp need? I paid 7"})
	if len(got.Charts) != 2 || got.Text != "I think 50.\n\nLamps\na: 1\n\nLamps\na: 1" {
		t.Errorf("got %+v", got)
	}
	if parts := got.Parts(true); len(parts) != 1 || parts[0] != (Part{"I think 50.", Written}) {
		t.Errorf("got the parts %+v", parts)
	}
	take(t, a, Choice{Text: "and now?"})
	all := ""
	for _, s := range show.calls[2].Seen {
		all += s.Text + "|" + s.Asked + "\n"
	}
	for _, want := range []string{"I paid 7|\n", "40 watts", "I have 3 lamps|", `11 bulbs|{"at":"shelf 12"}`, "and now?"} {
		if !strings.Contains(all, want) {
			t.Errorf("without %q: %q", want, all)
		}
	}
	for _, own := range []string{"50", "99", time.Now().Format("2006") + ","} {
		if strings.Contains(all, own) {
			t.Errorf("with %q, which is from the model or the program: %q", own, all)
		}
	}
}
