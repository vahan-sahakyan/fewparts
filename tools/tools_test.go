package tools

import (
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
