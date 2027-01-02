package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestMemoryTools(t *testing.T) {
	m := &coretest.FakeMemory{}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, step := range []struct {
		tool core.Tool
		text string
		want string
	}{
		{Remember{m}, "Please remember that the lamp is upstairs", "Saved as 1. Undo: /forget_1"},
		{Remember{m}, "Don't let me forget the lamp oil", "Saved as 2. Undo: /forget_2"},
		{Pin{m}, "Remember me", "Saved as 3. Undo: /forget_3"},
		{Find{m, []string{core.Note}}, "lamp", "[1] 2026-01-02  The lamp is upstairs\n[2] 2026-01-02  Don't let me forget the lamp oil"},
		{Find{m, []string{core.Note}}, "nothing", "Nothing in memory about that."},
		{Forget{Memory: m}, "2", "Forgotten: 2."},
		{Forget{Memory: m}, "99", "There is no 99 in memory."},
	} {
		if got := coretest.Tool(t, step.tool, core.Call{Text: step.text, At: at, Key: step.text}); got.Text != step.want {
			t.Errorf("%q: got %q, want %q", step.text, got.Text, step.want)
		}
	}
	// A search goes through all conversations, and says what is from another one.
	m.Save(t.Context(), core.Item{Kind: core.Said, Text: "the ladder is red", At: at, Talk: "a"})
	for talk, want := range map[string]string{"a": "You said: the ladder is red", "b": "You said in another conversation: the ladder is red"} {
		if got := coretest.Tool(t, Find{m, []string{core.Said}}, core.Call{Text: "ladder", Talk: talk}).Text; got != "[4] 2026-01-02  "+want {
			t.Errorf("in %s: got %q", talk, got)
		}
	}
	// What one conversation has is not kept for all of them yet, but what somebody saved is.
	for text, fine := range map[string]bool{"the ladder is red": true, "the lamp is upstairs": false} {
		if _, err := (Remember{m}).Check(t.Context(), core.Call{Text: text, By: core.ByModel}); (err == nil) != fine {
			t.Errorf("%q: %v", text, err)
		}
	}
	if pinned, _ := m.List(t.Context(), core.Pinned); len(pinned) != 1 || pinned[0].Text != "Remember me" {
		t.Errorf("pinned: %v", pinned)
	}
	for _, bad := range []struct {
		tool core.Tool
		text string
	}{{Remember{m}, " "}, {Remember{m}, strings.Repeat("ж", core.MaxText+1)}, {Pin{m}, ""}, {Find{m, nil}, "the"}, {Forget{Memory: m}, "the lamp"}} {
		if _, err := bad.tool.Check(t.Context(), core.Call{Text: bad.text}); err == nil {
			t.Errorf("%T took %.20q", bad.tool, bad.text)
		}
	}
}

func TestStatus(t *testing.T) {
	root := t.TempDir()
	for path, text := range map[string]string{
		"proc/uptime":                          "1036800.55 2000.1",
		"proc/loadavg":                         "0.10 0.32 0.40 1/234 5678",
		"proc/meminfo":                         "MemTotal:        3700000 kB\nMemFree:          100000 kB\nMemAvailable:    1900000 kB\n",
		"sys/class/thermal/thermal_zone0/temp": "41000\n",
		"sys/class/thermal/thermal_zone1/temp": "47500\n",
	} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(path)), 0o755)
		os.WriteFile(filepath.Join(root, path), []byte(text), 0o644)
	}
	failed := "model.service loaded failed failed Local model\n"
	command := func(_ context.Context, name string, _ ...string) (string, error) {
		if name == "df" {
			return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda2 229700000 120000000 101000000 54% /\n", nil
		}
		return failed, nil
	}
	got := coretest.Tool(t, Status{Root: root, Command: command}, core.Call{Text: "How is the server?"}).Text
	want := "On for 12 days, since " + time.Now().Add(-1036800*time.Second).Format("Monday, 2 January 2006") + ".\nProcessor: 0.3 tasks at a time over the last 5 minutes, 48 °C.\nMemory: 1.9 of 3.7 GB free.\nDisk: 101 of 230 GB free.\nServices that failed: model.service."
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	failed = ""
	if got := coretest.Tool(t, Status{Root: root, Command: command}, core.Call{}).Text; !strings.HasSuffix(got, "none has failed.") {
		t.Errorf("got %q", got)
	}
	nothing := func(context.Context, string, ...string) (string, error) { return "", errors.New("not found") }
	if got := coretest.Tool(t, Status{Root: t.TempDir(), Command: nothing}, core.Call{}).Text; !strings.Contains(got, "can't see") {
		t.Errorf("on a machine that shows nothing: got %q", got)
	}
	t.Log(coretest.Tool(t, Status{}, core.Call{}).Text) // this machine
}

func TestRememberFits(t *testing.T) {
	for text, want := range map[string]bool{
		"put it in your notes: the code is 12": true, "are you able to forget things?": false, "could you keep this: the code is 12?": true,
	} {
		if got := (Remember{}).Fits(text); got != want {
			t.Errorf("%q: got %v", text, got)
		}
	}
}

func TestChecks(t *testing.T) {
	list, err := LoadChecks("../run/checks.json") // the ones that come with the program
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		c.Command = func(_ context.Context, name string, args ...string) (string, error) {
			if name != c.Argv[0] || !slices.Equal(args, c.Argv[1:]) {
				t.Errorf("%s ran %s %q", c.Name, name, args)
			}
			return "one\n\x1b[31mtwo\x1b[0m\tthree\x07\n\n", nil
		}
		// What the person or a model says never gets into the command.
		if got := coretest.Tool(t, c, core.Call{Text: "; rm -rf /", Args: []byte(`{"run": "reboot"}`)}).Text; got != "one\ntwo three" {
			t.Errorf("%s: got %q", c.Name, got)
		}
	}

	check := func(out string, err error) Check {
		return Check{Name: "updates", What: "List the updates.", Argv: []string{"apt"}, None: "None.", Command: func(context.Context, string, ...string) (string, error) { return out, err }}
	}
	bad := errors.New("exit status 1")
	for _, tc := range []struct {
		check         Check
		alone, status string
	}{
		{check("", nil), "None.", "None."},
		{check("a\nb\n", nil), "a\nb", "Updates: 2. /updates shows them."},
		// A check that didn't work never looks like one that found nothing.
		{check("", bad), "I couldn't look: apt didn't work, exit status 1.", "/updates didn't work, so I don't know about that."},
		{check("no such option\n", bad), "I couldn't look: apt didn't work, exit status 1.\nno such option", "/updates didn't work, so I don't know about that."},
		{check(strings.Repeat("x\n", 33), nil), strings.Repeat("x\n", 30) + "... and 3 more.", "Updates: 33. /updates shows them."},
	} {
		if got := coretest.Tool(t, tc.check, core.Call{}).Text; got != tc.alone {
			t.Errorf("got %q, want %q", got, tc.alone)
		}
		quiet := tc.check
		quiet.None = "" // it has nothing to say when it is silent, so it isn't in the overview
		nothing := func(context.Context, string, ...string) (string, error) { return "", bad }
		if got := coretest.Tool(t, Status{Checks: []Check{quiet, tc.check}, Root: t.TempDir(), Command: nothing}, core.Call{}).Text; got != tc.status {
			t.Errorf("status: got %q, want %q", got, tc.status)
		}
	}
}

// These run real commands.
func TestCommand(t *testing.T) {
	t.Setenv("TELEGRAM_TOKEN", "secret")
	run := func(argv ...string) string {
		o, err := Check{Name: "x", Argv: argv}.Run(t.Context(), core.Call{})
		if err != nil {
			t.Fatal(err)
		}
		return o.Text
	}
	if got := run("env"); strings.Contains(got, "secret") || !strings.Contains(got, "PATH=") {
		t.Errorf("a command got to see %q", got)
	}
	if got := run("echo", "$HOME; date"); got != "$HOME; date" { // there is no shell
		t.Errorf("got %q", got)
	}
	if got := run("ls", "/not/there"); !strings.Contains(got, "didn't work") || !strings.Contains(got, "/not/there") {
		t.Errorf("got %q", got)
	}
	if got := run("no-such-program"); !strings.Contains(got, "didn't work") {
		t.Errorf("got %q", got)
	}
	if got := run("sh", "-c", "yes | head -c 1000000"); !strings.HasSuffix(got, " more.") || len(got) > 200 {
		t.Errorf("got %d characters", len(got))
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := (Check{Argv: []string{"sleep", "9"}}).Run(ctx, core.Call{}); err == nil {
		t.Error("the program stops, and the check says that it's done")
	}
}

func TestCommandTalks(t *testing.T) {
	if out, err := command(t.Context(), "head", "-c", "3000000", "/dev/zero"); err != nil || len(out) != 64<<10 {
		t.Errorf("got %d bytes, %v", len(out), err)
	}
}

func TestLoadChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checks.json")
	for text, want := range map[string]string{
		`[]`: "",
		`[{"name": "disks", "what": "Show the disks.", "run": ["df"]}]`:                            "",
		`[{"name": "disks", "what": "Show the disks.", "run": "df"}]`:                              "string",
		`[{"name": "disks", "what": "Show the disks."}]`:                                           `"run" is missing`,
		`[{"name": "two words", "what": "Show the disks.", "run": ["df"]}]`:                        "one word",
		`[{"name": "disks", "run": ["df"]}]`:                                                       `"what"`,
		`[{"name": "disks", "what": "Show the disks.", "run": ["df"], "asks": true}]`:              "asks", // it can only look
		`[{"name": "disks", "what": "Show the disks.", "run": ["df"], "none": "No disks."}] extra`: "after",
	} {
		os.WriteFile(path, []byte(text), 0o600)
		_, err := LoadChecks(path)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %v, want %q", text, err, want)
		}
	}
	if _, err := LoadChecks(path + "x"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

// A model may have a text from memory. Then it is there already.
func TestNotTwice(t *testing.T) {
	m := &coretest.FakeMemory{}
	id, _ := m.Save(t.Context(), core.Item{Kind: core.Pinned, Text: "I live in the green house"})
	_, err := Remember{m}.Check(t.Context(), core.Call{Text: "i live in the green house ", By: core.ByModel})
	if err == nil || err.Error() != fmt.Sprintf("it is in memory already, as %d", id) {
		t.Errorf("got %v", err)
	}
	if _, err := (Remember{m}).Check(t.Context(), core.Call{Text: "I live in the green house", By: core.ByName}); err != nil {
		t.Errorf("the person may: %v", err)
	}
}

// A look that finds nothing says so, and the program shows it only if there is nothing else.
func TestFindsNothing(t *testing.T) {
	m := &coretest.FakeMemory{}
	m.Save(t.Context(), core.Item{Kind: core.Note, Text: "the lamp is upstairs", At: time.Now()})
	for words, nothing := range map[string]bool{"lamp": false, "violin": true} {
		if o, err := (Find{m, []string{core.Note}}).Run(t.Context(), core.Call{Text: words}); err != nil || o.Nothing != nothing {
			t.Errorf("%s: got %+v, %v", words, o, err)
		}
	}
}
