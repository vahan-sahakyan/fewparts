package hands

import (
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// online is what systemd does for each connection, without its walls.
func online(t *testing.T, seconds string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				f, err := conn.(*net.UnixConn).File()
				if err != nil {
					return
				}
				defer f.Close()
				cmd := exec.Command("python3", "-I", "../recipes/online/run.py", seconds)
				cmd.Stdin = f
				cmd.Run()
			}()
		}
	}()
	return path
}

func TestSocket(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip(err)
	}
	path := online(t, "30")
	contract(t, Socket{Path: path, Time: time.Second}, time.Second)
	r, err := Socket{Path: path, Whole: true}.Run(t.Context(), "sh", "-c", "echo first; head -c 1000000 /dev/zero | tr '\\0' x; echo last; exit 3")
	if err != nil || !r.Cut || r.Code != 3 || !strings.HasPrefix(r.Out, "first\n") || !strings.HasSuffix(r.Out, "xlast\n") {
		t.Errorf("a long one: got %d bytes, code %d, cut %v, %v", len(r.Out), r.Code, r.Cut, err)
	}
	began := time.Now()
	if r, err := (Socket{Path: path}).Run(t.Context(), "sh", "-c", "sleep 50 & echo here"); err != nil || r.Out != "here\n" || time.Since(began) > 5*time.Second {
		t.Errorf("one that leaves something behind: got %+v, %v after %v", r, err, time.Since(began))
	}
	if _, err := (Socket{Path: online(t, "1")}).Run(t.Context(), "sleep", "50"); !errors.Is(err, ErrSlow) {
		t.Errorf("its own clock: got %v", err)
	}
	if _, err := (Socket{Path: path + "-none"}).Run(t.Context(), "true"); err == nil || !strings.Contains(err.Error(), "no way to the internet") {
		t.Errorf("nobody there: got %v", err)
	}
	// Here nothing holds it back, so it must not count as closed.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if h, err := FindOnline(t.Context(), Socket{Path: path}); h != nil || err == nil || !strings.Contains(err.Error(), "a program could reach") {
		t.Errorf("without a wall: got %v, %v", h, err)
	}
}
