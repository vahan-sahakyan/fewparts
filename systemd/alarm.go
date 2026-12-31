// Package systemd lets the service manager of a Linux machine wake the program. It implements remind.Alarm.
package systemd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/vahan-sahakyan/fewparts/remind"
)

// cont is SIGCONT on Linux. A program that doesn't wait for it ignores it, so a timer
// that is left over after a crash does no harm.
const cont = syscall.Signal(18)

// Alarm is a transient timer of the user's systemd, a new one for each time. It lives in memory, so no file is
// written and nothing has to be reloaded, and it is gone after a restart of the machine. That is fine, because the
// program looks at what is due when it starts, and sets it again. The unit holds a time and a process number only.
type Alarm struct {
	name    string
	rings   chan struct{}
	n       int
	current string // the timer that is set
}

// NewAlarm needs a systemd that runs for this user. name is what the timers are called.
func NewAlarm(ctx context.Context, name string) (*Alarm, error) {
	if err := run(ctx, "systemctl", "--user", "show", "--property=Version"); err != nil {
		return nil, fmt.Errorf("no systemd for this user: %w", err)
	}
	a := &Alarm{name: name, rings: make(chan struct{}, 1)}
	woken := make(chan os.Signal, 1)
	signal.Notify(woken, cont)
	go func() {
		for range woken {
			remind.Ring(a.rings)
		}
	}()
	return a, nil
}

func (a *Alarm) Rings() <-chan struct{} { return a.rings }

func (a *Alarm) Set(ctx context.Context, at time.Time) error {
	ctx = context.WithoutCancel(ctx) // half a command could leave a timer that nobody knows of
	if a.current != "" {             // it may have rung and be gone, so an error says nothing
		run(ctx, "systemctl", "--user", "stop", a.current+".timer")
		a.current = ""
	}
	if at.IsZero() {
		return nil
	}
	if !at.After(time.Now()) {
		remind.Ring(a.rings)
		return nil
	}
	a.n++
	name := fmt.Sprintf("%s-%d-%d", a.name, os.Getpid(), a.n) // a name that was never used can't be in the way
	seconds := at.Add(time.Second - 1).Unix()                 // a full second, and never too early
	a.current = name
	return run(ctx, "systemd-run", "--user", "--quiet", "--collect", "--unit="+name,
		fmt.Sprintf("--on-calendar=@%d", seconds), "--timer-property=AccuracySec=1ms", // the default is a minute
		"/bin/sh", "-c", fmt.Sprintf("kill -CONT %d", os.Getpid()))
}

func run(ctx context.Context, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return errors.Join(fmt.Errorf("%s: %w", name, err), errors.New(strings.TrimSpace(string(out))))
	}
	return nil
}
