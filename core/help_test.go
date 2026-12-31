package core_test

import (
	"strings"
	"testing"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// What the assistant says about its tools follows the tools that are there.
func TestKnowsItsTools(t *testing.T) {
	lamp := &tool{final: true, about: About{Name: "lamp", What: "Switch the lamp.", Does: Looks}}
	kettle := &tool{final: true, about: About{Name: "kettle", What: "Boil water.", Does: Looks}}
	system := ""
	a := &Agent{Memory: &coretest.FakeMemory{}, Pick: &ByMeaning{Meaning: &coretest.FakeMeaning{}, Least: 0.6},
		Model: coretest.FakeModel(func(p Prompt) (Message, error) { system = p.System; return text("Hello."), nil })}
	for _, there := range [][]Tool{{lamp}, {lamp, kettle}, {kettle}, {}} {
		a.Tools = there
		say(t, a, "/new")
		list, picked := say(t, a, "/help"), say(t, a, "which tools can you use?")
		if list != picked {
			t.Errorf("asked in words: got %q, want the list", picked)
		}
		say(t, a, "good morning")
		for _, one := range []*tool{lamp, kettle} {
			want := false
			for _, x := range there {
				want = want || x == Tool(one)
			}
			if strings.Contains(list, "/"+one.about.Name+" - "+one.about.What) != want {
				t.Errorf("%d tools, %s: the list is %q", len(there), one.about.Name, list)
			}
			if strings.Contains(system, "/"+one.about.Name) != want {
				t.Errorf("%d tools, %s: the model reads %q", len(there), one.about.Name, system)
			}
		}
	}
	if len(lamp.calls)+len(kettle.calls) != 0 {
		t.Error("asking about the tools has run one")
	}
}

func TestClash(t *testing.T) {
	named := func(names ...string) *Agent {
		a := &Agent{}
		for _, n := range names {
			a.Tools = append(a.Tools, &tool{about: About{Name: n}})
		}
		return a
	}
	if err := named("lamp", "kettle").Clash(); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"lamp", "help", "new", "yes", "start"} {
		if err := named("lamp", name).Clash(); err == nil || !strings.Contains(err.Error(), "/"+name) {
			t.Errorf("a second /%s: got %v", name, err)
		}
	}
}
