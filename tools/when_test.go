package tools

import (
	_ "embed"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

//go:embed testdata/times.txt
var times string

func TestWhen(t *testing.T) {
	now := time.Date(2026, 12, 30, 14, 30, 0, 0, time.Local) // a Wednesday
	right, all := 0, 0
	for line := range strings.Lines(times) {
		text, want, ok := strings.Cut(strings.TrimSpace(line), " | ")
		if !ok {
			continue
		}
		all++
		at, err := When(now, text)
		got := at.Format("2006-01-02 15:04")
		var question core.Unclear
		if errors.As(err, &question) {
			got = "ask"
		}
		if got != want {
			t.Errorf("%q: got %s (%v), want %s", text, got, err, want)
			continue
		}
		right++
	}
	t.Logf("%d of %d", right, all)
}
