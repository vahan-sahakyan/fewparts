package core_test

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"testing"

	. "github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/tools"
)

//go:embed testdata/claims.txt
var claims string

// No tool ran, so nothing may sound as if one had. And whatever the model wrote, the program says what became
// of the message: it is kept, or it isn't saved.
func TestHonest(t *testing.T) {
	const unsaved = "\n\nI haven't saved this. /yes saves it."
	for line := range strings.Lines(claims) {
		f := strings.Split(strings.TrimSpace(line), " | ")
		if len(f) != 3 || strings.HasPrefix(line, "#") {
			continue
		}
		offer := func(question string) string {
			return "\n\nI haven't done anything yet. " + question + " Answer yes or no."
		}
		for _, keep := range []bool{false, true} {
			want, tells := strings.CutSuffix(f[2], " SAVE")
			if want == "=" || keep && tells && !strings.Contains(f[1], "the reminder") && (want == "I see." || want == "Let me know if you need anything else!" || strings.Contains(f[1], "note") || strings.Contains(f[1], "remember")) {
				want = f[1]
			}
			want = strings.NewReplacer(" SAVE?", offer("Should I save that?"), " REMINDERS", offer("Should I look at your reminders?"), "REMINDERS", offer("Should I look at your reminders?"),
				" REMIND", offer("Should I set a reminder for that?"), "REMIND", offer("Should I set a reminder for that?"), "STATUS", offer("Should I look at how the server is doing?")).Replace(want)
			want = strings.TrimSpace(want)
			if tells && !keep {
				want += unsaved
			}
			m := &coretest.FakeMemory{}
			seen, marks := "", 0
			a := &Agent{Memory: m, Keep: keep, Kept: func(context.Context) error { marks++; return nil },
				Tools: []Tool{tools.Remember{Memory: m}, tools.Status{}, remind.Remind{}, remind.List{}},
				Model: coretest.FakeModel(func(p Prompt) (Message, error) {
					var all []string
					for _, one := range p.Messages {
						all = append(all, one.Text)
					}
					seen = strings.Join(all, "\n")
					return text(f[1]), nil
				})}
			got := say(t, a, f[0])
			if got != want {
				t.Errorf("%q, keep %v\n got %q\nwant %q", f[1], keep, got, want)
			}
			if all, _ := m.List(t.Context(), Said); len(all) != marks || tells && keep && marks != 1 || !keep && marks != 0 {
				t.Errorf("%q: %d kept, and marked %d times", f[0], len(all), marks)
			}
			say(t, a, "and now something else")
			if strings.Contains(seen, "/yes") || !strings.Contains(got, f[1]) && strings.Contains(seen, f[1]) {
				t.Errorf("the model sees a receipt or its own claim: %q", seen)
			}
		}
	}
}

func TestReceipt(t *testing.T) {
	m := &coretest.FakeMemory{}
	answer := "I've noted that."
	a := &Agent{Memory: m, Tools: []Tool{tools.Remember{Memory: m}}, Model: coretest.FakeModel(func(Prompt) (Message, error) { return text(answer), nil })}
	want := func(message, want string) {
		t.Helper()
		if got := say(t, a, message); got != want {
			t.Errorf("%q: got %q, want %q", message, got, want)
		}
	}
	want("the car was serviced", "I see.\n\nI haven't saved this. /yes saves it.")
	want("/yes", "Saved as 1. Undo: /forget_1")
	answer = "Saved as 2. Is there more?" // the model has seen how the program says it
	want("the bike was serviced", "Is there more?\n\nI haven't saved this. /yes saves it.")

	a.Keep = true
	want("the boat was serviced too", "Is there more?\n\nKept as 2. Undo: /forget_2") // also if it is kept, nobody but the program writes this
	answer = "I've noted that."
	want("the plane was serviced as well", "I've noted that.\n\nKept as 3. Undo: /forget_3")
	marks := 0
	a.Kept = func(context.Context) error { marks++; return nil }
	want("the train was serviced again", "I've noted that.")
	a.Kept = func(context.Context) error { return errors.New("no marks here") }
	want("the bus was serviced again", "I've noted that.\n\nKept as 5. Undo: /forget_5")
	if marks != 1 {
		t.Errorf("%d marks", marks)
	}
	a.Memory = full{m} // then nothing is kept, and the person gets to know that
	want("the tram was serviced today", "I see.\n\nI haven't saved this. /yes saves it.")
}

// full is a memory that takes nothing any more.
type full struct{ Memory }

func (full) Save(context.Context, Item) (int64, error) { return 0, errors.New("the disk is full") }
