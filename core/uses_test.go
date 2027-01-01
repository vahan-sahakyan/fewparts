package core

import (
	"slices"
	"testing"
)

// The line that an answer is from, and none if it is from somewhere else.
func TestUses(t *testing.T) {
	facts := []Fact{
		{Page: "farm", Text: "The farm has two houses: one of brick for the family, and a barn of wood for the cows."},
		{Page: "pond", Text: "The pump by the pond needs 2.5 kW, measured on 2026-05-01."},
		{Page: "gate", Text: "From the road, nobody gets in at night, because the gate is locked."},
	}
	for _, tc := range []struct{ question, answer, want string }{
		{"what is the barn for the cows made of?", "Of wood.", "farm"},
		{"what does the pump need?", "It needs 2.5 kW by the pond.", "pond"},
		{"what does the pump by the pond need now?", "The pump by the pond takes 1.9 kW, measured just now.", ""}, // a command said that
		{"can a stranger come in?", "No, the gate is locked at night.", "gate"},
		{"can a stranger come in?", "No.", ""}, // it is from there, but nobody can tell
		{"who feeds the horse on the farm?", "Nothing is written down about a horse on the farm.", ""},
		{"who feeds the horse on the farm?", "I don't know. The handbook only has the pond and the gate.", ""},
		{"what is 15 percent of 240?", "That is 36.", ""},
	} {
		got := ""
		for _, f := range uses(tc.answer, tc.question, facts) {
			got += f.Page
		}
		if got != tc.want {
			t.Errorf("%q to %q: %q", tc.answer, tc.question, got)
		}
	}
}

func TestStems(t *testing.T) {
	for text, want := range map[string][]string{
		"copies copied copying copy":                              {"copy"},
		"It stopped, and stops when it stop":                      {"stop"},
		"the Wi-Fi":                                               {"wi", "fi", "wifi"},
		"Is the address of this bus here?":                        {"address", "bus"},
		"what do you know about it?":                              nil,
		"k3d has 3 nodes, and the node a string":                  {"k3d", "3", "nod", "string"},
		"\u043a\u043e\u0448\u043a\u0438 \u0441\u043f\u044f\u0442": {"\u043a\u043e\u0448\u043a\u0438", "\u0441\u043f\u044f\u0442"},
	} {
		if got := Stems(text); !slices.Equal(got, want) {
			t.Errorf("%q: %q", text, got)
		}
	}
}
