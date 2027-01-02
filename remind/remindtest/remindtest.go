// Package remindtest checks the parts that package remind needs. Run it against yours.
package remindtest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/remind"
)

// Store checks an empty remind.Store.
func Store(t *testing.T, s remind.Store) {
	t.Helper()
	ctx := t.Context()
	at := time.Unix(time.Now().Unix(), 0)
	all := func() []remind.Reminder {
		t.Helper()
		got, err := s.Reminders(ctx)
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(got, func(a, b remind.Reminder) int { return int(a.ID - b.ID) })
		return got
	}
	add := func(r remind.Reminder) int64 {
		t.Helper()
		id, err := s.AddReminder(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if got := all(); len(got) != 0 {
		t.Fatalf("a new store has %v", got)
	}
	once := add(remind.Reminder{Text: "say 'hi'; --", At: at, Key: "a"})
	often := add(remind.Reminder{Text: "water", Plain: true, At: at.Add(time.Hour), Repeat: "0 9 * * *", Talk: "garden"})
	if once == often || once <= 0 || add(remind.Reminder{Text: "again", At: at, Key: "a"}) != once || add(remind.Reminder{Text: "no key", At: at}) == often {
		t.Fatal("the same key has to give the same ID, and nothing else may")
	}
	got := all()
	if len(got) != 3 || got[0].Text != "say 'hi'; --" || !got[0].At.Equal(at) || !got[0].Last.IsZero() || got[0].Repeat != "" || got[1].Repeat != "0 9 * * *" || got[0].Plain || !got[1].Plain || got[0].Talk != "" || got[1].Talk != "garden" {
		t.Fatalf("got %+v", got)
	}

	over := got[0]
	over.Last, over.At, over.Talk = at.Add(time.Minute), time.Time{}, "kitchen"
	if err := s.ChangeReminder(ctx, over); err != nil {
		t.Fatal(err)
	}
	if got := all()[0]; !got.At.IsZero() || !got.Last.Equal(at.Add(time.Minute)) || got.Text != over.Text || got.Talk != "kitchen" {
		t.Errorf("one that is over: got %+v", got)
	}
	if add(remind.Reminder{Text: "again", At: at, Key: "a"}) != once || !all()[0].At.IsZero() {
		t.Error("the message of one that is over came again, and it is set again")
	}
	if err := s.DeleteReminder(ctx, often); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteReminder(ctx, often); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("deleted twice: got %v", err)
	}
	if err := s.ChangeReminder(ctx, remind.Reminder{ID: often, At: at}); !errors.Is(err, core.ErrNotFound) || len(all()) != 2 {
		t.Errorf("a deleted one came back: %v, %v", err, all())
	}
	if id := add(remind.Reminder{Text: "new", At: at}); id == often {
		t.Error("the ID of a deleted one is used again")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.AddReminder(ctx, remind.Reminder{Text: "x", At: at}); err == nil {
		t.Error("a cancelled call must return an error")
	}
}

// Alarm checks a remind.Alarm. late is how late it may ring.
func Alarm(t *testing.T, a remind.Alarm, late time.Duration) {
	t.Helper()
	set := func(at time.Time) {
		t.Helper()
		if err := a.Set(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	rings := func(within time.Duration) bool {
		select {
		case <-a.Rings():
			return true
		case <-time.After(within):
			return false
		}
	}
	defer a.Set(context.WithoutCancel(t.Context()), time.Time{})

	at := time.Now().Add(2 * time.Second)
	set(at)
	if !rings(2*time.Second + late) {
		t.Fatal("it did not ring")
	}
	off := time.Since(at)
	if off < 0 {
		t.Errorf("it rang %v too early", -off)
	}
	t.Logf("%T rang %v after its time", a, off.Round(100*time.Microsecond))

	set(time.Now().Add(-time.Hour))
	if !rings(late) {
		t.Error("a time that is over has to ring right away")
	}
	set(time.Now().Add(time.Second))
	set(time.Now().Add(time.Hour))
	if rings(time.Second + late) {
		t.Error("it rang for a time that was replaced")
	}
	set(time.Now().Add(time.Second))
	set(time.Time{})
	if rings(time.Second + late) {
		t.Error("it rang after it was cleared")
	}
	set(time.Time{}) // clearing twice is fine
}

// FakeStore keeps reminders in a slice. It is for tests, and it passes Store too.
type FakeStore struct {
	Err  error
	mu   sync.Mutex
	all  []remind.Reminder
	last int64
}

func (f *FakeStore) AddReminder(ctx context.Context, r remind.Reminder) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := errors.Join(f.Err, ctx.Err()); err != nil {
		return 0, err
	}
	for _, old := range f.all {
		if r.Key != "" && r.Key == old.Key {
			return old.ID, nil
		}
	}
	f.last++
	r.ID = f.last
	f.all = append(f.all, r)
	return r.ID, nil
}

func (f *FakeStore) Reminders(context.Context) ([]remind.Reminder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.all), nil
}

func (f *FakeStore) ChangeReminder(_ context.Context, r remind.Reminder) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return f.Err
	}
	for i, old := range f.all {
		if old.ID == r.ID {
			f.all[i].At, f.all[i].Repeat, f.all[i].Last, f.all[i].Talk = r.At, r.Repeat, r.Last, r.Talk
			return nil
		}
	}
	return core.ErrNotFound
}

func (f *FakeStore) DeleteReminder(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	before := len(f.all)
	f.all = slices.DeleteFunc(f.all, func(r remind.Reminder) bool { return r.ID == id })
	if len(f.all) == before {
		return core.ErrNotFound
	}
	return nil
}
