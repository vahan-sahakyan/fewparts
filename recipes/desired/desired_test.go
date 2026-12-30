package desired

import (
	"context"
	"errors"
	"maps"
	"testing"
	"testing/synctest"
	"time"
)

// flaky fails every second change.
type flaky struct {
	have map[string]string
	n    int
}

func (f *flaky) fail() error {
	if f.n++; f.n%2 == 1 {
		return errors.New("no luck")
	}
	return nil
}
func (f *flaky) List(context.Context) (map[string]string, error) { return maps.Clone(f.have), nil }
func (f *flaky) Set(_ context.Context, name, settings string) error {
	if err := f.fail(); err != nil {
		return err
	}
	f.have[name] = settings
	return nil
}
func (f *flaky) Remove(_ context.Context, name string) error {
	if err := f.fail(); err != nil {
		return err
	}
	delete(f.have, name)
	return nil
}

func TestLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // a fake clock, so the minutes below take no time
		want := map[string]string{"a": "1", "b": "2", "c": "3"}
		s := &flaky{have: map[string]string{"b": "old", "stray": "x"}}
		var broken error
		settle := func() { // ten rounds
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
			defer cancel()
			Loop(ctx, time.Minute, func() (map[string]string, error) { return want, broken }, s)
		}

		settle()
		if !maps.Equal(s.have, want) {
			t.Fatalf("after failures: got %v, want %v", s.have, want)
		}

		s.have["a"] = "changed by hand"
		settle()
		if !maps.Equal(s.have, want) {
			t.Fatalf("after a change by hand: got %v", s.have)
		}

		good := want
		want, broken = nil, errors.New("cannot read the file")
		settle()
		if !maps.Equal(s.have, good) {
			t.Fatalf("an unreadable file changed things: %v", s.have)
		}
	})
}
