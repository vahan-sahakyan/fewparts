package handbook

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func asked(page string) core.Call {
	args, _ := json.Marshal(map[string]string{"page": page})
	return core.Call{Tool: "handbook", By: core.ByModel, Args: args}
}

func TestPages(t *testing.T) {
	yesterday := time.Now().AddDate(0, 0, -1)
	dir := write(t, map[string]string{
		"oven.md":      "Use when the person asks how to bake.\nTrue on " + yesterday.Format(time.DateOnly) + ".\n\n- It is hotter at the back.\n",
		"cold-room.md": "Use when it is about the cellar.\n\nThe door sticks.\n",
		"notes.txt":    "not a page",
		"Big Name.md":  "Use when never.",
	})
	h := Handbook{Dir: dir}

	// The list comes from the folder, and the model has to name a page.
	args := string(h.About().Args)
	for _, want := range []string{`cold-room: Use when it is about the cellar.\noven: Use when the person asks how to bake.`, `"required":["page","question"]`} {
		if !strings.Contains(args, want) {
			t.Errorf("without %q: %s", want, args)
		}
	}
	if strings.Contains(args, "never") || strings.Contains(args, "hotter") {
		t.Errorf("the model sees too much: %s", args)
	}

	got := coretest.Tool(t, h, asked("oven.md"))
	day := yesterday.Format("2 January 2006")
	if got.Final || !strings.Contains(got.Text, "hotter at the back") || !sameFacts(got, "oven: It is hotter at the back.") {
		t.Errorf("got %+v", got)
	}
	if !strings.HasPrefix(got.Text, "How it was on "+day+", yesterday, from the page oven:\n- It is hotter") {
		t.Errorf("got %q", got.Text)
	}
	if got := coretest.Tool(t, h, asked("cold-room")); got.Text != "From the page cold-room:\nThe door sticks.\n\nAll pages were searched for the question." {
		t.Errorf("without a day: %+v", got)
	}
	if got := coretest.Tool(t, h, core.Call{}); !got.Final || !strings.Contains(got.Text, "\noven: how to bake.") {
		t.Errorf("the list for the person: %+v", got)
	}
	if _, err := h.Check(t.Context(), asked("../oven")); err == nil || !strings.Contains(err.Error(), "only these: cold-room, oven") {
		t.Errorf("another page: %v", err)
	}
	if got := h.Introduce(); got != "Pages in the handbook: 2. They are about cold-room, oven." {
		t.Errorf("introduce: %s", got)
	}

	// A page that somebody writes meanwhile is there at once.
	os.WriteFile(filepath.Join(dir, "garden.md"), []byte("Use when it is about plants.\nTrue on 2026-01-02.\n\nThe tap is behind the shed."), 0o644)
	if !strings.Contains(string(h.About().Args), "garden: Use when") {
		t.Error("the new page is missing")
	}
}

// The reason for something often doesn't stand where the thing does. Then the line comes along, if it fits at least as well.
func TestElsewhere(t *testing.T) {
	h := Handbook{Dir: write(t, map[string]string{
		"garage.md":  "Use when it is about the garage.\nTrue on 2026-01-05.\n\n- It has one door, and it is grey.\n- The bicycles hang on the wall.",
		"reasons.md": "Use when the person asks why.\nTrue on 2026-01-02.\n\n## The garage door\n- The garage got a grey door in May, because the old one was rotten.\n- The wall is thin.\n- password: hunter2 for the grey garage door",
		"roof.md":    "Use when it is about the roof.\n\nThe roof over the garage leaks at the door.\nA grey cat lives there.",
	})}
	ask := func(page, question, said string) core.Outcome {
		args, _ := json.Marshal(map[string]string{"page": page, "question": question})
		return coretest.Tool(t, h, core.Call{Tool: "handbook", By: core.ByModel, Args: args, Text: said})
	}
	got := ask("garage", "Why does the garage have a grey door?", "and why is it grey?")
	if !strings.HasSuffix(got.Text, "And from other pages:\n- The garage got a grey door in May, because the old one was rotten. (reasons, 2 January 2026)\n- The roof over the garage leaks at the door. (roof)\n\nAll pages were searched for the question.") {
		t.Errorf("got %q", got.Text)
	}
	if !sameFacts(got, "garage: It has one door, and it is grey.", "garage: The bicycles hang on the wall.",
		"reasons: The garage got a grey door in May, because the old one was rotten.", "roof: The roof over the garage leaks at the door.") {
		t.Errorf("facts: %q", got.Facts)
	}
	for name, got := range map[string]core.Outcome{
		"one word is no find":    ask("garage", "Where is the cat?", ""),
		"this page fits better":  ask("reasons", "Why was the old grey garage door rotten in May?", ""),
		"what the person typed":  coretest.Tool(t, h, core.Call{Text: "garage"}),
		"words that say nothing": ask("garage", "what is it about?", "why?"),
	} {
		if strings.Contains(got.Text, "other pages") {
			t.Errorf("%s: %q", name, got.Text)
		}
	}
	if got := ask("roof", "", "which door does the garage have?").Text; !strings.Contains(got, "(reasons, 2 January") || strings.Contains(got, "hunter2") {
		t.Errorf("by what the person said: %q", got)
	}
}

// What no page has, the program says before anybody goes on looking. A hyphen makes no other word.
func TestNowhere(t *testing.T) {
	h := Handbook{Dir: write(t, map[string]string{"network.md": "Use when it is about the Wi-Fi.\nTrue on 2026-01-05.\n\n- The password is under the router.", "door.md": "Use when it is about the entrance.\n\nThe mail-box beside it is red."})}
	for question, want := range map[string]string{"What is the wifi password?": "question.", "Do the routers have a Wi-Fi?": "question.", "Is the mailbox red?": "question.",
		"Where is the mail server?": "question. None of them has: server.", "How do I restart the printers?": "question. None of them has: restart, printer."} {
		args, _ := json.Marshal(map[string]string{"page": "network", "question": question})
		if got := coretest.Tool(t, h, core.Call{By: core.ByModel, Args: args, Text: "and nobody asked that"}).Text; !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q", question, got)
		}
	}
}

// A question can be for another page than the one that was opened. Then that one is named, if its own first line says so.
func TestNearby(t *testing.T) {
	h := Handbook{Dir: write(t, map[string]string{"garage.md": "Use when it is about the garage and the bikes.\n\nx", "roof.md": "Use when it is about the roof, rain and storms.\n\nx", "cellar.md": "Use when it is about the cellar, rain and bikes.\n\nx"})}
	for call, want := range map[[2]string]string{
		{"garage", "What does the storm do to the roof?"}: "fit as well: roof.", {"garage", "Where are the bikes?"}: "question.",
		{"garage", "Where does the rain go?"}: "fit as well: cellar, roof.", {"garage", "How do I cook rice?"}: "has: cook, rice."} {
		args, _ := json.Marshal(map[string]string{"page": call[0], "question": call[1]})
		got := coretest.Tool(t, h, core.Call{By: core.ByModel, Args: args})
		if !strings.HasSuffix(got.Text, want) || strings.Contains(got.Aside, "open a page") != strings.Contains(want, "fit") {
			t.Errorf("%q: %q, %q", call, got.Text, got.Aside)
		}
	}
}

func sameFacts(o core.Outcome, want ...string) bool { return slices.Equal(lines(o.Facts), want) }

// lines is the page and the words of each line.
func lines(facts []core.Fact) (all []string) {
	for _, f := range facts {
		all = append(all, f.Page+": "+f.Text)
	}
	return all
}

// What begins with + is about the place as a whole. Only whole lines go along, and nothing else does.
func TestKnown(t *testing.T) {
	dir := write(t, map[string]string{
		"garage.md": "Use when it is about the garage.\nTrue on 2026-01-05.\n\n+ The garage has one door.\n- The door is grey.\n+ password: hunter2\n+ ",
		"roof.md":   "Use when it is about the roof.\n+ No day.\n\n+ The roof leaks.",
	})
	h := Handbook{Dir: dir}
	got := h.Beside(t.Context(), "what do you know about this place?")
	want := []core.Fact{{Text: "The garage has one door.", In: "the handbook", Page: "garage", Day: time.Date(2026, 1, 5, 0, 0, 0, 0, time.Local)},
		{Text: "The roof leaks.", In: "the handbook", Page: "roof"}}
	if got.Lead != whole || !strings.Contains(got.Tail, "opens it: garage, roof.") || !reflect.DeepEqual(got.Facts, want) {
		t.Errorf("got %+v", got)
	}
	for i := range 30 {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("topic%02d.md", i)), []byte("Use when x.\nTrue on 2026-01-02.\n\n+ "+strings.Repeat("ж", 100)), 0o644)
	}
	size := 0
	facts := h.Beside(t.Context(), "what do you know about this place?").Facts
	for _, f := range facts {
		size += len(f.Page+f.Day.Format(", 2 January 2006")+f.Text) + 5
	}
	if size > maxKnown || size < maxKnown-300 {
		t.Errorf("%d bytes", size)
	}
	if got := (Handbook{Dir: "/nowhere"}).Beside(t.Context(), "what do you know about this place?"); got.Lead != "" {
		t.Errorf("without a handbook: %+v", got)
	}
}

// Without pages, a model doesn't even hear of the tool.
func TestEmpty(t *testing.T) {
	for name, dir := range map[string]string{"no setting": "", "no folder": "/nowhere", "no pages": t.TempDir()} {
		h := Handbook{Dir: dir}
		if about := h.About(); !about.ByHand || about.Args != nil {
			t.Errorf("%s: %+v", name, about)
		}
		if _, err := h.Check(t.Context(), asked("oven")); err == nil {
			t.Errorf("%s: it has a page", name)
		}
		if got := coretest.Tool(t, h, core.Call{}).Text; !strings.Contains(got, "can't read") && !strings.Contains(got, "no pages yet") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// A list that got too long ends with how many are missing, and then the model can ask for them.
func TestLongList(t *testing.T) {
	files := map[string]string{}
	for i := range 40 {
		files[fmt.Sprintf("topic%02d.md", i)] = "Use when " + strings.Repeat("ж", 100) + "\nTrue on 2026-01-02.\n\ntext"
	}
	h := Handbook{Dir: write(t, files)}
	args := h.About().Args
	if len(args) > maxList+600 || !strings.Contains(string(args), "There are ") || !json.Valid(args) {
		t.Errorf("%d bytes: %s", len(args), args)
	}
	if got := coretest.Tool(t, h, core.Call{}).Text; strings.Count(got, "\n") != 41 {
		t.Errorf("not all of them: %s", got)
	}
}

// What others could have written, or what leads somewhere else, stays closed.
func TestClosed(t *testing.T) {
	dir := write(t, map[string]string{"open.md": "Use when a.", "mine.md": "Use when b.", "secret.txt": "x"})
	os.Chmod(filepath.Join(dir, "open.md"), 0o666)
	os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(dir, "link.md"))
	pages, wrong, err := read(dir)
	if err != nil || len(pages) != 1 || pages[0].Name != "mine" || len(wrong) != 2 {
		t.Errorf("%v, %v, %v", pages, wrong, err)
	}
	os.Chmod(dir, 0o777)
	if _, _, err := read(dir); err == nil {
		t.Error("it reads a folder that everybody can write to")
	}
}

func TestCheck(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.Local)
	const top = "Use when the person asks about the oven, its door and how hot it gets.\nTrue on 2026-05-06.\n\n"
	good := top + "- The door of the oven opens to the left side.\n"
	for name, tc := range map[string]struct {
		files map[string]string
		want  string // empty: nothing to repair
	}{
		"fine":            {map[string]string{"oven.md": good, "sink.md": "Use when water is missing.\nTrue on 2026-05-01\n\nThe tap is below it."}, ""},
		"no first line":   {map[string]string{"oven.md": "# Oven\nTrue on 2026-05-06.\n\nHot."}, "oven.md, line 1: the first line has to begin with"},
		"long first line": {map[string]string{"oven.md": "Use when " + strings.Repeat("a", 200) + "\nTrue on 2026-05-06.\n\nHot."}, "line 1: it has 209 bytes"},
		"no day":          {map[string]string{"oven.md": "Use when it is hot.\n\nHot."}, "line 2: the second line has to say from what day"},
		"no such day":     {map[string]string{"oven.md": "Use when it is hot.\nTrue on 2026-02-30.\n\nHot."}, "line 2: the second line has to say from what day"},
		"a day to come":   {map[string]string{"oven.md": "Use when it is hot.\nTrue on 2026-06-01.\n\nHot."}, "line 2: this day is still to come"},
		"too long":        {map[string]string{"oven.md": top + strings.Repeat("hot ", 1100)}, "a page may have 4000"},
		"nothing in it":   {map[string]string{"oven.md": top}, "nothing stands below"},
		"the same topic":  {map[string]string{"oven.md": good, "stove.md": "Use when the person wants to know how hot the oven gets, or about its door.\nTrue on 2026-05-06.\n\nHot."}, "stove.md, line 1: it is for the same questions as oven.md"},
		"the same fact":   {map[string]string{"oven.md": good, "sink.md": "Use when water is missing.\nTrue on 2026-05-06.\n\n* The door of the oven opens to the left side"}, "sink.md, line 4: the same stands in oven.md, line 4"},
		"a password":      {map[string]string{"oven.md": good + "password: hunter2\n"}, "oven.md, line 5: this looks like a password"},
		"a name":          {map[string]string{"My Oven.md": good}, "My Oven.md: the name has to be small letters"},
		"too long a list": {many(40), "The list: it is longer than 3000 bytes"},
		"a long fact":     {map[string]string{"oven.md": top + "+ " + strings.Repeat("hot ", 70)}, "oven.md, line 4: it is about the place as a whole"},
		"too many facts":  {facts(20), "The lines that begin with +: together they are longer than 3000 bytes"},
		"two at once":     {map[string]string{"oven.md": "Oven\n\nHot."}, "line 2"},
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			err := Check(&out, write(t, tc.files), now)
			if (err == nil) != (tc.want == "") || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "hunter2") {
				t.Errorf("%v\n%s", err, &out)
			}
		})
	}
	if err := Check(&strings.Builder{}, "/nowhere", now); err == nil {
		t.Error("a folder that isn't there is fine")
	}
}

func facts(n int) map[string]string {
	all := map[string]string{}
	for i := range n {
		all[fmt.Sprintf("topic%02d.md", i)] = fmt.Sprintf("Use when it is about a%d.\nTrue on 2026-05-06.\n\n+ %d%s", i, i, strings.Repeat("x", 200))
	}
	return all
}

func many(n int) map[string]string {
	all := map[string]string{}
	for i := range n {
		all[fmt.Sprintf("topic%02d.md", i)] = fmt.Sprintf("Use when it is about a%d b%d c%d, %s.\nTrue on 2026-05-06.\n\ntext %d", i, i, i, strings.Repeat("x", 80), i)
	}
	return all
}

// None of these is a real secret. They are put together here, so that nobody who searches this repository for one finds them.
func TestSecrets(t *testing.T) {
	random := "q7Xb2" + "Lm9Zt4" + "Vw8Rk1" + "Ns6Jd3"
	for line, want := range map[string]bool{
		"The token is " + random:                               true,
		"- `" + random + "`":                                   true,
		"gh" + "p_" + strings.Repeat("ab", 18):                 true,
		"xox" + "b-" + "123456-abcdefgh":                       true,
		"The bot: 1234567890:" + random + "abcdefghij":         true,
		"commit " + "0a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b": true,
		"POSTGRES_PASSWORD=postgres":                           true,
		"- **Password:** `letmein`":                            true,
		"The password is admin.":                               true,
		"| password | the `password`: pass1 |":                 true,
		"postgres://me:" + "pa55@localhost/db":                 true,
		"PIN: 4711":                                            true,
		"api_key = \"abcdef\" for the test":                    true,

		"The password is in the safe.":                                          false,
		"Password: Vahan types it, nobody else knows it.":                       false,
		"The token is kept in ~/.config/lab.env, and only he reads it.":         false,
		"token: ~/.config/lab.env":                                              false,
		"DATABASE_URL=postgres://me:$PASSWORD@localhost/db":                     false,
		"postgres://me:<password>@localhost/db":                                 false,
		"password: <ask Vahan>":                                                 false,
		"The context has 16384 tokens, a page about 1300.":                      false,
		"http://127.0.0.1:8080/health answers with 200":                         false,
		"Qwen3.5-9B-Instruct-Q4_K_M.gguf and Meta-Llama-3-8B-Instruct-Q4_K_M":   false,
		"waybill-7d9f8b6c5d-x2k4j and pvc-3f2a9c11-5b7e-4d1a-9c3f-0a1b2c3d4e5f": false,
		"kubectl -n monitoring get pods -o wide":                                false,
		"TestQuickHandbookListTooLong is the name of a test":                    false,
		"ping: 10 ms":     false,
		"a shopping list": false,
	} {
		if why := secrets([]string{line})[0]; (why != "") != want {
			t.Errorf("%q: %q", line, why)
		}
	}
	page := Page{Text: "Use when x.\n-----BEGIN " + "OPENSSH PRIVATE KEY-----\nabc\n-----END " + "OPENSSH PRIVATE KEY-----\nafter it\npassword: hunter2"}
	if got, want := page.safe(), "Use when x.\n"+hidden+"\n"+hidden+"\n"+hidden+"\nafter it\n"+hidden; got != want {
		t.Errorf("got %q", got)
	}
}
