package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
		{Forget{m}, "2", "Forgotten: 2."},
		{Forget{m}, "99", "There is no 99 in memory."},
	} {
		if got := coretest.Tool(t, step.tool, core.Call{Text: step.text, At: at, Key: step.text}); got.Text != step.want {
			t.Errorf("%q: got %q, want %q", step.text, got.Text, step.want)
		}
	}
	if pinned, _ := m.List(t.Context(), core.Pinned); len(pinned) != 1 || pinned[0].Text != "Remember me" {
		t.Errorf("pinned: %v", pinned)
	}
	for _, bad := range []struct {
		tool core.Tool
		text string
	}{{Remember{m}, " "}, {Remember{m}, strings.Repeat("ж", core.MaxText+1)}, {Pin{m}, ""}, {Find{m, nil}, "the"}, {Forget{m}, "the lamp"}} {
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
	got := coretest.Tool(t, Status{root, command}, core.Call{Text: "How is the server?"}).Text
	want := "On for 12 days.\nProcessor: 0.3 tasks at a time over the last 5 minutes, 48 °C.\nMemory: 1.9 of 3.7 GB free.\nDisk: 101 of 230 GB free.\nServices that failed: model.service."
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	failed = ""
	if got := coretest.Tool(t, Status{root, command}, core.Call{}).Text; !strings.HasSuffix(got, "none has failed.") {
		t.Errorf("got %q", got)
	}
	nothing := func(context.Context, string, ...string) (string, error) { return "", errors.New("not found") }
	if got := coretest.Tool(t, Status{t.TempDir(), nothing}, core.Call{}).Text; !strings.Contains(got, "can't see") {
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
