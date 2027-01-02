// Package hands runs programs somewhere and says what they print. "Somewhere" is the point of it: here as this
// user, as another user who owns nothing, or on another machine. Whoever uses it doesn't know.
package hands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Hands is a place to run programs. There is no shell in between, so nothing in an argument means anything.
type Hands interface {
	// Run returns an error if the program could not run at all, or took too long. What it said until then is in the
	// Result. A program that ran and failed is no error: that is its Code.
	Run(ctx context.Context, argv ...string) (Result, error)
}

type Result struct {
	Out, Err string
	Code     int
	Cut      bool // it had more to say than MaxOut, and was stopped there. With Whole, the middle is missing instead
}

const (
	MaxOut  = 64 << 10 // bytes of each kind
	maxTime = 20 * time.Second
)

var ErrSlow = errors.New("it took too long")

// Local runs programs here, as the user of this program. They can do and read what it can.
type Local struct {
	Time  time.Duration // the most that one may take. 0 means 20 seconds
	Whole bool          // let a talkative one go on to its end. For programs that do more than look
}

func (l Local) Run(ctx context.Context, argv ...string) (Result, error) {
	return run(ctx, orElse(l.Time), l.Whole, argv)
}

func orElse(d time.Duration) time.Duration {
	if d == 0 {
		return maxTime
	}
	return d
}

// SSH runs programs as somebody else, on this machine or on another one, with nothing but the SSH that is there
// already. There has to be a POSIX shell and timeout from coreutils.
type SSH struct {
	To    string // like lab@127.0.0.1
	Key   string // the file with the private key. Only this one is tried
	Time  time.Duration
	Whole bool // see Local

	program string // ssh, except in tests
}

func (s SSH) Run(ctx context.Context, argv ...string) (Result, error) {
	most := orElse(s.Time)
	// The other end stops the program by itself, because it would not notice that this end is gone.
	line, err := quoted(append([]string{"timeout", "-k", "2", fmt.Sprintf("%.1f", most.Seconds())}, argv...))
	if err != nil {
		return Result{}, err
	}
	program := s.program
	if program == "" {
		program = "ssh"
	}
	r, err := run(ctx, most+10*time.Second, s.Whole, append([]string{program, "-T", "-i", s.Key, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
		"-o", "ConnectTimeout=5", "-o", "ClearAllForwardings=yes", "-o", "StrictHostKeyChecking=accept-new", "--", s.To},
		"LC_ALL=C.UTF-8 "+line))
	if err != nil || r.Cut && !s.Whole {
		return r, err
	}
	switch r.Code {
	case 124, 137: // from timeout
		return r, ErrSlow
	case 255: // from ssh
		return r, fmt.Errorf("no way to %s: %s", s.To, strings.TrimSpace(r.Err))
	}
	return r, nil
}

// passed is what a program gets to know from this one. The rest stays here, above all the tokens.
// quoted makes one line for a shell, which reads the same arguments out of it again.
func quoted(argv []string) (string, error) {
	line := make([]string, len(argv))
	for i, arg := range argv {
		if strings.ContainsRune(arg, 0) {
			return "", errors.New("an argument with a zero byte")
		}
		line[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return strings.Join(line, " "), nil
}

var passed = []string{"PATH", "HOME", "USER", "LOGNAME", "TZ", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}

func run(ctx context.Context, most time.Duration, whole bool, argv []string) (Result, error) {
	if len(argv) == 0 {
		return Result{}, errors.New("no program")
	}
	limited, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	cmd := exec.CommandContext(limited, argv[0], argv[1:]...)
	cmd.WaitDelay = time.Second // it may have started others, which keep the output open
	cmd.Env = []string{"LC_ALL=C.UTF-8"}
	for _, name := range passed {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	out, wrong := start{stop: !whole}, start{}
	cmd.Stdout, cmd.Stderr = &out, &wrong
	err := cmd.Run()
	r := Result{Out: out.String(), Err: wrong.String(), Cut: out.full}
	var failed *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return r, ctx.Err()
	case r.Cut && !whole: // then it did not end by itself, and its code means nothing
		return r, nil
	case limited.Err() != nil:
		return r, ErrSlow
	case errors.As(err, &failed):
		if r.Code = failed.ExitCode(); r.Code < 0 {
			return r, fmt.Errorf("it was stopped: %v", failed)
		}
		return r, nil
	}
	return r, err
}

// start keeps the first part of what is written, so that a talkative program doesn't fill the memory. If it isn't
// stopped there, it keeps as much of the end, because that is where a program says how it went.
// The Buffer has a name, because io.Copy would find its ReadFrom otherwise, and never call Write.
type start struct {
	kept       bytes.Buffer
	end        []byte
	stop, full bool
	lost       int // bytes between the two
}

func (s *start) String() string {
	between := ""
	if s.lost > 0 {
		between = fmt.Sprintf("\n(%d bytes are left out here)\n", s.lost)
	}
	return s.kept.String() + between + string(s.end)
}

var errFull = errors.New("that is enough")

func (s *start) Write(p []byte) (int, error) {
	free := MaxOut - s.kept.Len()
	s.kept.Write(p[:min(len(p), free)])
	if len(p) > free {
		s.full = true
		if s.stop {
			return free, errFull // the program loses its reader, and ends
		}
		s.end = append(s.end, p[free:]...)
		if len(s.end) > 2*MaxOut { // not each time, that would copy it again and again
			s.lost += len(s.end) - MaxOut
			s.end = append([]byte(nil), s.end[len(s.end)-MaxOut:]...)
		}
	}
	return len(p), nil
}
