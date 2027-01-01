package hands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// contract is what every way to run a program has to keep. most is how long the Hands let one take.
func contract(t *testing.T, h Hands, most time.Duration) {
	t.Helper()
	ctx := t.Context()
	odd := []string{"", " ", "a b", "'", `"`, `'\''`, `\`, "$HOME", "`id`", "$(id)", "; id", "a\nb", "*", "~", "-n", "Ողջույն", "&", "| cat", "#", "!!"}
	r, err := h.Run(ctx, append([]string{"printf", "[%s]\n"}, odd...)...)
	if want := "[" + strings.Join(odd, "]\n[") + "]\n"; err != nil || r.Out != want || r.Code != 0 || r.Cut {
		t.Errorf("the arguments came as %q, %v, want %q", r.Out, err, want)
	}

	if r, err := h.Run(ctx, "sh", "-c", "echo out; echo wrong >&2; exit 3"); err != nil || r.Out != "out\n" || r.Err != "wrong\n" || r.Code != 3 {
		t.Errorf("a program that fails: got %+v, %v", r, err)
	}
	if r, err := h.Run(ctx, "no-such-program"); err == nil && r.Code == 0 {
		t.Errorf("a program that isn't there: got %+v", r)
	}
	if _, err := h.Run(ctx, "echo", "a\x00b"); err == nil {
		t.Error("a zero byte in an argument: no error")
	}

	began := time.Now()
	if r, err := h.Run(ctx, "yes", strings.Repeat("x", 100)); err != nil || !r.Cut || len(r.Out) != MaxOut || time.Since(began) > most {
		t.Errorf("a talkative program: got %d bytes, cut %v, %v after %v", len(r.Out), r.Cut, err, time.Since(began))
	}
	began = time.Now()
	if r, err := h.Run(ctx, "sh", "-c", "echo first; exec sleep 60"); !errors.Is(err, ErrSlow) || r.Out != "first\n" || time.Since(began) > most+3*time.Second {
		t.Errorf("a slow program: got %+v, %v after %v", r, err, time.Since(began))
	}

	if r, err := h.Run(ctx, "sh", "-c", "read answer; echo \"got $answer\""); err != nil || r.Out != "got \n" { // nobody is there to type
		t.Errorf("a program that asks something: got %+v, %v", r, err)
	}

	ctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := h.Run(ctx, "sleep", "60"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: got %v", err)
	}
}

func TestLocal(t *testing.T) {
	t.Setenv("TELEGRAM_TOKEN", "secret")
	contract(t, Local{Time: time.Second}, time.Second)
	if r, _ := (Local{}).Run(t.Context(), "env"); strings.Contains(r.Out, "secret") {
		t.Error("the program gets to see the token")
	}
}

// A program that does more than look may not be stopped because it talks.
func TestWhole(t *testing.T) {
	program := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(program, []byte(fakeSSH), 0o755)
	for name, h := range map[string]Hands{"here": Local{Whole: true}, "ssh": SSH{To: "lab@x", Whole: true, program: program}} {
		r, err := h.Run(t.Context(), "sh", "-c", "echo first; head -c 1000000 /dev/zero | tr '\\0' x; echo last; exit 3")
		if err != nil || !r.Cut || r.Code != 3 || !strings.HasPrefix(r.Out, "first\n") || !strings.HasSuffix(r.Out, "xlast\n") || len(r.Out) > 4*MaxOut || !strings.Contains(r.Out, "bytes are left out here") {
			t.Errorf("%s: got %d bytes, code %d, cut %v, %v", name, len(r.Out), r.Code, r.Cut, err)
		}
	}
	if _, err := (SSH{To: "lab@x", Whole: true, Time: time.Second, program: program}).Run(t.Context(), "yes"); !errors.Is(err, ErrSlow) {
		t.Errorf("one that never ends: got %v", err)
	}
}

// This ssh does what sshd does: it gives everything after the address to a shell, as one line.
const fakeSSH = `#!/bin/sh
while [ "$1" != -- ]; do echo "$1" >> "$0.log"; shift; done
shift
echo "$1" >> "$0.log"; shift
[ -e "$0.down" ] && { echo "Connection refused" >&2; exit 255; }
exec env -i PATH="$PATH" sh -c "$*"
`

func TestSSH(t *testing.T) {
	program := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(program, []byte(fakeSSH), 0o755); err != nil {
		t.Fatal(err)
	}
	s := SSH{To: "lab@127.0.0.1", Key: "/keys/hands", Time: time.Second, program: program}
	contract(t, s, time.Second)

	log, _ := os.ReadFile(program + ".log")
	lines := strings.Split(string(log), "\n")
	if !slices.Contains(lines, "/keys/hands") || !slices.Contains(lines, "IdentitiesOnly=yes") || !slices.Contains(lines, "lab@127.0.0.1") {
		t.Errorf("ssh got %q", lines)
	}
	os.WriteFile(program+".down", nil, 0o600)
	if _, err := s.Run(t.Context(), "true"); err == nil || err.Error() != "no way to lab@127.0.0.1: Connection refused" {
		t.Errorf("got %v", err)
	}
}
