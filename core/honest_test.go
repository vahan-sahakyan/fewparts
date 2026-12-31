package core_test

import (
	_ "embed"
	"strings"
	"testing"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/tools"
)

//go:embed testdata/claims.txt
var claims string

// No tool ran, so nothing may sound as if one had.
func TestHonest(t *testing.T) {
	for line := range strings.Lines(claims) {
		f := strings.Split(strings.TrimSpace(line), " | ")
		if len(f) != 3 || strings.HasPrefix(line, "#") {
			continue
		}
		offer := func(question string) string {
			return "\n\nI haven't done anything yet. " + question + " Answer yes or no."
		}
		want := strings.NewReplacer("SAVE", offer("Should I save that?"), "REMINDERS", offer("Should I look at your reminders?"),
			"REMIND", offer("Should I set a reminder for that?"), "STATUS", offer("Should I look at how the server is doing?")).Replace(f[2])
		want = strings.TrimSpace(strings.ReplaceAll(want, " \n", "\n"))
		if want == "=" {
			want = f[1]
		}
		m := &coretest.FakeMemory{}
		seen := ""
		a := &Agent{Memory: m, Tools: []Tool{tools.Remember{Memory: m}, tools.Status{}, tools.Remind{Memory: m}, tools.Reminders{Memory: m}},
			Model: coretest.FakeModel(func(p Prompt) (Message, error) {
				var all []string
				for _, one := range p.Messages {
					all = append(all, one.Text)
				}
				seen = strings.Join(all, "\n")
				return text(f[1]), nil
			})}
		if got := say(t, a, f[0]); got != want {
			t.Errorf("%q\n got %q\nwant %q", f[1], got, want)
		}
		if want != f[1] {
			if say(t, a, "and now something else"); strings.Contains(seen, f[1]) {
				t.Errorf("the model still sees its claim: %q", seen)
			}
		}
	}
}

func TestHonestThenYes(t *testing.T) {
	m := &coretest.FakeMemory{}
	a := &Agent{Memory: m, Tools: []Tool{tools.Remember{Memory: m}}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text("I've noted that."), nil })}
	say(t, a, "the car was serviced")
	if got := say(t, a, "yes"); !strings.HasPrefix(got, "Saved as 1.") {
		t.Errorf("got %q", got)
	}
	say(t, a, "the bike was serviced")
	if got := say(t, a, "no"); got != "All right, I left it." { // it is not asked twice
		t.Errorf("got %q", got)
	}
	a.Keep = true
	if got := say(t, a, "the boat was serviced too"); got != "I've noted that." { // and now it is true
		t.Errorf("got %q", got)
	}
}
