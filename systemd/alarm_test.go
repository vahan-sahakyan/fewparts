package systemd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/remind/remindtest"
)

// This needs a systemd that runs for the user, and leaves nothing behind.
func TestAlarm(t *testing.T) {
	a, err := NewAlarm(t.Context(), "fewparts-test")
	if err != nil {
		t.Skip(err)
	}
	remindtest.Alarm(t, a, 1500*time.Millisecond) // it counts in full seconds
}

// A program that stops while it sets the alarm must still be able to clear it.
func TestStopped(t *testing.T) {
	a, err := NewAlarm(t.Context(), "fewparts-stopped")
	if err != nil {
		t.Skip(err)
	}
	for i := range 10 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i)*time.Millisecond)
		a.Set(ctx, time.Now().Add(time.Hour))
		cancel()
		a.Set(ctx, time.Time{})
	}
	out, err := exec.Command("systemctl", "--user", "list-units", "--all", "--no-legend", fmt.Sprintf("fewparts-stopped-%d-*", os.Getpid())).Output()
	if err != nil || len(out) != 0 {
		t.Errorf("left behind: %s, %v", out, err)
	}
}

// How long it takes to set the alarm. The one of the program itself needs no time at all.
func BenchmarkSet(b *testing.B) {
	a, err := NewAlarm(b.Context(), "fewparts-test")
	if err != nil {
		b.Skip(err)
	}
	for b.Loop() {
		if err := a.Set(b.Context(), time.Now().Add(time.Hour)); err != nil {
			b.Fatal(err)
		}
	}
	a.Set(b.Context(), time.Time{})
}
