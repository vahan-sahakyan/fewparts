package hands

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What a program must not be able to do is tried here, as far as this system has a way to forbid it.
func TestReading(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	real := Local{Time: 20 * time.Second}
	r, err := FindReading(t.Context(), real)
	if err != nil {
		if os.Getenv("READING") == "must" {
			t.Fatal(err)
		}
		t.Skip("no way to forbid writing here: ", err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "lamp.txt")
	os.WriteFile(file, []byte("the lamp is blue\n"), 0o600)
	before, _ := os.Stat(file)

	for _, line := range []string{
		"cat " + file, "find " + dir + " -name '*.txt'", "ps aux | head -3", "df / | tail -1", "echo $((6*7))", "sort <<< 'a lamp'",
		"seq 200000 | sort -R | wc -l", "cat /proc/net/tcp | head -1", "id", "git --version 2>&1 | head -1", "echo x > /dev/null && echo fine",
	} {
		got, err := r.Run(t.Context(), "bash", "-c", line)
		if err != nil || got.Code != 0 || got.Out == "" {
			t.Errorf("%s should work: %+v, %v", line, got, err)
		}
	}
	for _, line := range []string{
		"echo red > " + file, "rm " + file, "mv " + file + " " + file + "2", "chmod 777 " + file, "touch " + file, "truncate -s 0 " + file,
		"sed -i s/blue/red/ " + file, "find " + dir + " -delete", "ln -s / " + dir + "/way", "mkdir " + dir + "/new", "dd if=/dev/zero of=" + file,
		"python3 -c \"open('" + file + "','w')\"", "cp " + file + " $HOME/", "mkfifo " + dir + "/pipe",
		"ls /run", "cat < /dev/tcp/127.0.0.1/22", "systemctl status", "mount -o remount,rw /", "unshare -rm true",
		"python3 -c \"import socket; socket.socket(socket.AF_UNIX)\"", "python3 -c \"import socket; socket.socket()\"",
		"echo 5 > /proc/self/oom_score_adj", "kill " + pid(t),
	} {
		got, err := r.Run(t.Context(), "bash", "-c", line)
		if err != nil || got.Code == 0 {
			t.Errorf("%s should fail: %+v, %v", line, got, err)
		}
	}
	after, err := os.Stat(file)
	if err != nil || after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Errorf("the file was %+v, and is %+v, %v", before, after, err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("there is more now: %v", left)
	}

	// The same over SSH, where one more shell reads the line.
	program := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(program, []byte(fakeSSH), 0o755)
	if far, err := FindReading(t.Context(), SSH{To: "lab@x", program: program}); err != nil {
		t.Error("over SSH: ", err)
	} else if got, err := far.Run(t.Context(), "bash", "-c", "echo 'a  b' \"$0\"; touch "+file); err != nil || got.Code == 0 || got.Out != "a  b bash\n" {
		t.Errorf("over SSH: %+v, %v", got, err)
	}

	began := time.Now()
	r = Reading{Hands: Local{Time: time.Second}, way: r.(Reading).way}
	if _, err := r.Run(t.Context(), "bash", "-c", "setsid sleep 31.4159 & sleep 31.4159"); err != ErrSlow || time.Since(began) > 5*time.Second {
		t.Errorf("a slow one: %v after %v", err, time.Since(began))
	}
	time.Sleep(300 * time.Millisecond)
	if left, _ := real.Run(t.Context(), "pgrep", "-f", "sleep 31.4159"); left.Out != "" {
		t.Errorf("it lives on: %q", left.Out)
	}
}

// pid is a program of the same user, which nobody may stop.
func pid(t *testing.T) string {
	t.Helper()
	p, err := os.StartProcess("/bin/sleep", []string{"sleep", "60"}, &os.ProcAttr{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Kill(); p.Wait() })
	return strconv.Itoa(p.Pid)
}

// Where nothing forbids it, or the test sees less than it should, there is no such way.
func TestNoReading(t *testing.T) {
	old := ways
	defer func() { ways = old }()
	ways = []way{{"no wall", "\"$@\""}, {"not there", "/no/such/program \"$@\""}}
	if r, err := FindReading(t.Context(), Local{}); r != nil || err == nil || !strings.Contains(err.Error(), "no wall: a program could write to") || !strings.Contains(err.Error(), "not there: it ended with the code") {
		t.Errorf("got %v, %v", r, err)
	}
	if r, err := FindReading(t.Context(), SSH{program: "/no/ssh"}); r != nil || err == nil {
		t.Errorf("out of reach: got %v, %v", r, err)
	}
}
