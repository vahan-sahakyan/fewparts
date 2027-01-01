package jsonl

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func read(t *testing.T, f *Files) (all []core.Entry) {
	t.Helper()
	paths, err := f.files()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		for s := bufio.NewScanner(file); s.Scan(); {
			var e core.Entry
			if err := json.Unmarshal(s.Bytes(), &e); err != nil {
				t.Errorf("%s: %v in %q", path, err, s.Text())
			}
			all = append(all, e)
		}
	}
	return all
}

func TestLog(t *testing.T) {
	f := &Files{Dir: filepath.Join(t.TempDir(), "new", "conversations"), Days: 30}
	coretest.Log(t, f, func() []core.Entry { return read(t, f) })

	info, _ := os.Stat(f.Dir)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("the directory has the rights %v", info.Mode())
	}
	files, _ := os.ReadDir(f.Dir)
	for _, file := range files {
		if info, _ := file.Info(); info.Mode().Perm() != 0o600 {
			t.Errorf("%s has the rights %v", file.Name(), info.Mode())
		}
	}
}

// Every message in a file of its own, so one item goes out of several.
func TestDays(t *testing.T) {
	day := time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	f := &Files{Dir: t.TempDir(), Days: 10000, now: func() time.Time { day = day.AddDate(0, 0, 1); return day }}
	coretest.Log(t, f, func() []core.Entry { return read(t, f) })

	names := func() (all []string) {
		paths, _ := f.files()
		for _, p := range paths {
			all = append(all, filepath.Base(p))
		}
		return all
	}
	f = &Files{Dir: t.TempDir(), Days: 2, now: func() time.Time { return day }}
	os.WriteFile(filepath.Join(f.Dir, "0000-notes.jsonl"), []byte("mine"), 0o600)
	day = time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	for n := range 4 {
		if err := f.Write(core.Entry{Talk: "a", Number: n + 1, Sees: 1, Said: []string{"the lamp", "b", "the lamp", "d"}[n]}); err != nil {
			t.Fatal(err)
		}
		day = day.AddDate(0, 0, 1)
	}
	if got := names(); !slices.Equal(got, []string{"2026-01-03.jsonl", "2026-01-04.jsonl"}) {
		t.Errorf("got %q, want the last two days", got)
	}
	f.Days = 0 // switched off: nothing new, but what is there can still be forgotten
	if err := f.Write(core.Entry{Said: "new"}); err != nil || len(read(t, f)) != 2 {
		t.Errorf("it still writes: %v, %v", read(t, f), err)
	}
	if gone, err := f.Forget(core.Item{ID: 1, Text: "the lamp"}); gone != 2 || err != nil || len(names()) != 0 {
		t.Errorf("took out %d, %v, and left %q", gone, err, names())
	}
	if _, err := os.Stat(filepath.Join(f.Dir, "0000-notes.jsonl")); err != nil {
		t.Error("a file that isn't ours is gone")
	}
}

func TestForever(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	f := &Files{Dir: t.TempDir(), Days: Forever, now: func() time.Time { return now }}
	for range 5 {
		if err := f.Write(core.Entry{Said: "hi"}); err != nil {
			t.Fatal(err)
		}
		now = now.AddDate(20, 0, 0)
	}
	if all := read(t, f); len(all) != 5 {
		t.Errorf("%d of 5 are left", len(all))
	}
}

func TestAfterACrash(t *testing.T) {
	f := &Files{Dir: t.TempDir(), Days: 30}
	path := filepath.Join(f.Dir, time.Now().Format(time.DateOnly)+ending)
	if err := os.WriteFile(path, []byte(`{"said":"one","answer":"x"}`+"\n"+`{"said":"the la`), 0o600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(f.Dir, rewrite), []byte("half"), 0o600)
	if err := f.Write(core.Entry{Said: "two"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, rewrite)); err == nil {
		t.Error("the rest of a crash is still there")
	}
	text, _ := os.ReadFile(path)
	if lines := strings.Split(strings.TrimSpace(string(text)), "\n"); len(lines) != 3 || !strings.Contains(lines[2], `"two"`) {
		t.Errorf("got %q", lines)
	}
	if gone, err := f.Forget(core.Item{ID: 9, Text: "unknown"}); gone != 1 || err != nil { // half a line, which nobody can check
		t.Errorf("took out %d, %v", gone, err)
	}
	if got := read(t, f); len(got) != 2 {
		t.Errorf("got %v", got)
	}
}

// Two programs write while a third one rewrites the file again and again.
func TestTogether(t *testing.T) {
	const each = 150
	if dir := os.Getenv("JSONL_TEST_DIR"); dir != "" {
		f := &Files{Dir: dir, Days: 1}
		for range each {
			if err := f.Write(core.Entry{Said: "keep this"}); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	f := &Files{Dir: t.TempDir(), Days: 1}
	var wait sync.WaitGroup
	for range 2 {
		wait.Go(func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestTogether$")
			cmd.Env = append(os.Environ(), "JSONL_TEST_DIR="+f.Dir)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
	done := make(chan struct{})
	go func() { wait.Wait(); close(done) }()
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		if err := f.Write(core.Entry{Said: "the lamp"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Forget(core.Item{ID: 1, Text: "the lamp"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, f); len(got) != 2*each {
		t.Errorf("%d lines are left, want %d", len(got), 2*each)
	}
}

// Years of conversations: 30 messages a day, with what the tools said.
func BenchmarkYears(b *testing.B) {
	day := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	f := &Files{Dir: b.TempDir(), Days: 365000, now: func() time.Time { return day }}
	for n := range 3 * 365 {
		var text []byte
		for i := range 30 {
			line, _ := json.Marshal(core.Entry{At: day, Talk: fmt.Sprintf("talk %d", n), Number: i + 1, Sees: 1, Said: fmt.Sprintf("What about number %d of %d?", i, n), Items: []int64{int64(n + 10), 7000},
				Steps: []core.Step{{Tool: "find", How: "ran", Said: strings.Repeat("The lamp on the shelf is \"new\", and nobody knows it.\n", 60)}}, Answer: strings.Repeat("It is a nice day for a walk. ", 10)})
			text = append(append(text, line...), '\n')
		}
		if err := os.WriteFile(filepath.Join(f.Dir, day.Format(time.DateOnly)+ending), text, 0o600); err != nil {
			b.Fatal(err)
		}
		day = day.AddDate(0, 0, 1)
	}
	id := int64(500)
	b.Run("forget", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			id++
			if gone, err := f.Forget(core.Item{ID: id, Text: "the spare key is under the flowerpot in front of the house"}); err != nil || gone != 30 {
				b.Fatal(gone, err)
			}
		}
	})
	b.Run("write", func(b *testing.B) {
		for range b.N {
			day = day.AddDate(0, 0, 1) // the first one of a day looks for old files
			if err := f.Write(core.Entry{Said: "hi"}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
