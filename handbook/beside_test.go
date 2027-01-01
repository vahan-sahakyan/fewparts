package handbook

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// farm is a handbook about something that no other test and no example is about.
func farm(t *testing.T) Handbook {
	return Handbook{Dir: write(t, map[string]string{
		"barn.md": "Use when the person asks about the barn: the cows, the milking and the hay.\nTrue on 2026-05-02.\n\n+ The barn has room for twelve cows, and the milk goes to the dairy in Ashtarak.\n" +
			"- Milking is at 05:30 and at 17:00. The machine for it is rinsed with hot water afterwards.\n- The hay lies on the upper floor, and lasts until April.",
		"pump.md": "Use when the person asks how the fields get water: the pump, the pipes, and what to do when it stops.\nTrue on 2026-06-11.\n\n- The Grundfos pump stands by the pond, and its fuse is the third one in the grey box.\n" +
			"- If it hums and doesn't turn, air is in the pipe. Open the valve at the top until water comes.\n+ The fields are watered at night only, because the well is nearly empty by noon.",
		"reasons.md": "Use when the person asks why something was decided.\nTrue on 2026-04-20.\n\n- Sheep were sold in 2025, because the fence cost more than they brought in.\n- password: hunter2 for the fence",
		"wi-fi.md":   "Use when the person asks about the internet on the farm.\nTrue on 2026-03-01.\n\n- The antenna is on the silo, and the Wi-Fi reaches as far as the pond.",
	})}
}

func kind(b core.Beside) string {
	for name, lead := range map[string]string{"fits": fitting, "whole": whole, "nothing": instead, "page": nearest} {
		if strings.HasPrefix(b.Lead, lead) {
			return name
		}
	}
	return b.Lead
}

func TestBeside(t *testing.T) {
	h := farm(t)
	for _, tc := range []struct {
		text   string
		before []string
		kind   string
		line   string // how one of the lines begins
		has    string // in what stands around the lines
	}{
		// In other words than the page, and in other forms of the same ones.
		{"where do I find the fuse for the pump?", nil, "fits", "The Grundfos pump stands", ""},
		{"the pump is humming but nothing turns, what now?", nil, "fits", "If it hums", ""},
		{"when are the cows milked?", nil, "fits", "Milking is at 05:30", ""},
		{"what happened to our sheep", nil, "fits", "Sheep were sold", ""},
		{"does the wifi reach the barn?", nil, "fits", "The antenna is on the silo", ""},
		{"how fast is the Wi-Fi?", nil, "fits", "The antenna is on the silo", "No page has: fast."},
		{"tell me about the hay in the barn", nil, "fits", "The hay lies", ""},
		{"why did we buy a Grundfos and not a Wilo?", nil, "fits", "The Grundfos pump", "No page has: buy, wilo."},

		// What was said just before counts only for somebody who goes on from there.
		{"and why?", []string{"do we still have sheep?", "No, they were sold."}, "fits", "Sheep were sold", ""},
		{"how long does it last?", []string{"where is the hay?", "On the upper floor."}, "fits", "The hay lies", ""},
		{"and when are they milked?", []string{"how many cows are there in the barn?", strings.Repeat("The Grundfos pump stands by the pond, and the fence cost more. ", 5)}, "fits", "Milking is at 05:30", ""},
		{"and since when?", []string{"and why?", "The sheep were sold because of the fence."}, "fits", "Sheep were sold", ""},
		{"and why?", nil, "", "", ""},
		{"thank you!", []string{"do we still have sheep?", "No, they were sold."}, "", "", ""},
		{"is there a helicopter here?", []string{"do we still have sheep?", "No, they were sold."}, "nothing", "The barn has room", ""},
		{"how are you?", []string{"do we still have sheep?", "No, they were sold."}, "", "", ""},
		{"who painted the Mona Lisa?", []string{"do we still have sheep?", "No, they were sold."}, "", "", ""},

		// Small talk, general questions and news have no business with it.
		{"good evening", nil, "", "", ""},
		{"that was quick", nil, "", "", ""},
		{"what is 15 percent of 2025?", nil, "", "", ""},
		{"how do I bake bread?", nil, "", "", ""},
		{"what's the name of my cat?", nil, "", "", ""},
		{"I had a glass of water by the window", nil, "", "", ""},
		{"my sister comes at 17:00", nil, "", "", ""},
		{"", nil, "", "", ""},

		// About the place, and nobody wrote it down. The page that the person names may still help.
		{"who repairs the server?", nil, "nothing", "The barn has room", "No page has: repairs, server."},
		{"is there a helicopter here?", nil, "nothing", "The barn has room", "No page has: helicopter."},
		{"who insured the barn against fire?", nil, "page", "The barn has room", "No page has: insured, against, fire."},

		{"what do you know about the lab?", nil, "whole", "The barn has room", "opens it: barn, pump, reasons, wi-fi."},
		{"tell me about this place", nil, "whole", "The barn has room", ""},
		{"what is there here?", nil, "whole", "The barn has room", ""},
		{"I'm at the lab", nil, "", "", ""},
	} {
		b := h.Beside(t.Context(), tc.text, tc.before...)
		size := 0
		for _, f := range b.Facts {
			size += len(f.Text)
			if f.In != "the handbook" || f.Page == "" || f.Day.IsZero() || strings.Contains(f.Text, "hunter2") {
				t.Errorf("%q: %+v", tc.text, f)
			}
		}
		if kind(b) != tc.kind || (len(b.Facts) > 0) != (tc.line != "") || tc.line != "" && !slices.ContainsFunc(b.Facts, func(f core.Fact) bool { return strings.HasPrefix(f.Text, tc.line) }) || !strings.Contains(b.Lead+b.Tail, tc.has) || size > maxBeside {
			t.Errorf("%q after %q: %s, %q\n%s\n%s", tc.text, tc.before, kind(b), lines(b.Facts), b.Lead, b.Tail)
		}
	}
}

// Without lines about the place as a whole, there is only to say that nothing is written down.
func TestNothing(t *testing.T) {
	h := Handbook{Dir: write(t, map[string]string{"shed.md": "Use when it is about the garden.\n\n- The roses are red."})}
	b := h.Beside(t.Context(), "who repairs the server?")
	if b.Lead != nothing+" No page has: repairs, server." || b.Facts != nil || !strings.HasPrefix(b.Tail, admit) {
		t.Errorf("got %+v", b)
	}
	for _, dir := range []string{"", "/nowhere", t.TempDir()} {
		if b := (Handbook{Dir: dir}).Beside(t.Context(), "who repairs the server?"); b.Lead != "" {
			t.Errorf("%q: %+v", dir, b)
		}
	}
}

// However long the pages are, only a little goes along.
func TestBesideIsSmall(t *testing.T) {
	text := "Use when the person asks about the owl.\nTrue on 2026-05-02.\n\n- " + strings.Repeat("The owl is шумная. ", 100)
	for range 20 {
		text += "\n- The owl sleeps in the tree."
	}
	h := Handbook{Dir: write(t, map[string]string{"owl.md": text})}
	for _, question := range []string{"where does the owl sleep?", "is the owl a bird, and who pays for its food?"} {
		size := 0
		b := h.Beside(t.Context(), question)
		for _, f := range b.Facts {
			size += len(f.Text)
		}
		if size == 0 || size > maxBeside || len(b.Lead+b.Tail) > 900 {
			t.Errorf("%q: %d bytes, and %d around them", question, size, len(b.Lead+b.Tail))
		}
	}
}

// With a model for meanings, a line needs no word of the question. If that one is gone, the words still do.
func TestNear(t *testing.T) {
	h := Handbook{Dir: write(t, map[string]string{"shed.md": "Use when it is about the garden.\n\n- It is locked.\n- The roses are red."})}
	ask := func(text string) []string { return lines(h.Beside(t.Context(), text).Facts) }
	if got := ask("any key?"); got != nil {
		t.Errorf("by words: %q", got)
	}
	fake, keeps := &coretest.FakeMeaning{}, &coretest.FakeMeaning{}
	h.Near = &Near{Meaning: fake, Keeps: keeps, Least: 0.4}
	h.Warm(t.Context())
	made := keeps.Calls
	if got := ask("any key?"); !slices.Equal(got, []string{"shed: It is locked."}) {
		t.Errorf("by meaning: %q", got)
	}
	if got := ask("a joke, thanks?"); got != nil {
		t.Errorf("small talk: %q", got)
	}
	if fake.Calls != 3 || keeps.Calls != made { // one for each message
		t.Errorf("%d and %d calls after %d", fake.Calls, keeps.Calls, made)
	}
	fake.Err = errors.New("stopped")
	if got := ask("are the roses red?"); !slices.Equal(got, []string{"shed: The roses are red."}) {
		t.Errorf("without the model for meanings: %q", got)
	}
}
