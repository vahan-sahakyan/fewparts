package remind

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Alarm wakes the program at one time. It knows nothing about reminders: what is due stays in the Store,
// so the two can't disagree. Every implementation must pass remindtest.Alarm.
type Alarm interface {
	// Set makes Rings get a value at this time, or right away if it is over. It replaces what was set before,
	// and the zero time clears it.
	Set(ctx context.Context, at time.Time) error
	Rings() <-chan struct{}
}

// Worker says every reminder when it is due.
//
// Whatever wakes it, it does the same: look into the Store, say what is due, set the Alarm for the next one.
// So an alarm that rings twice or for nothing does no harm. One that never rings costs at most Look,
// because after that the worker looks anyway.
type Worker struct {
	Store Store
	Alarm Alarm
	Look  time.Duration // the safety net: how long to trust the alarm. 0 means a minute

	// Say brings a text to a conversation, and returns the one where it really went, because the first can be gone.
	// No error means that the person got it.
	Say Say

	changed chan struct{}
	tries   map[int64]try
}

type Say func(ctx context.Context, talk, text string) (went string, err error)

// try is what the worker knows about a reminder that is due and still there.
type try struct {
	got  time.Time // the person has it, and only the store doesn't know yet
	talk string    // and that is where
	wait time.Duration
	next time.Time
}

func NewWorker(s Store, a Alarm, say Say) *Worker {
	return &Worker{Store: s, Alarm: a, Say: say, changed: make(chan struct{}, 1), tries: map[int64]try{}}
}

// Changed makes the worker look again, because there is a new reminder.
func (w *Worker) Changed() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

const (
	keepOver  = 30 * 24 * time.Hour // so that the program can tell what the person got
	firstWait = 10 * time.Second
	mostWait  = 10 * time.Minute
)

// Run works until ctx ends. What was due while the program was off comes late, and only once.
// After a crash in the wrong moment a reminder can come twice, but none gets lost.
func (w *Worker) Run(ctx context.Context) {
	look, broken := w.Look, false
	if look == 0 {
		look = time.Minute
	}
	defer func() { w.Alarm.Set(context.WithoutCancel(ctx), time.Time{}) }() // nobody waits for it any more
	var set time.Time
	for {
		next := w.deliver(ctx)
		if ctx.Err() != nil {
			return
		}
		if !next.Equal(set) || broken {
			err := w.Alarm.Set(ctx, next)
			if err != nil && !broken && ctx.Err() == nil { // once is enough for the log
				log.Printf("reminders: the alarm does not work, so I look every %v: %v", look, err)
			}
			set, broken = next, err != nil
		}
		select {
		case <-ctx.Done():
			return
		case <-w.changed:
		case <-w.Alarm.Rings():
			set = time.Time{}
		case <-time.After(look):
		}
	}
}

// deliver says what is due, and returns when something is due next.
func (w *Worker) deliver(ctx context.Context) (next time.Time) {
	sooner := func(t time.Time) {
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}
	all, err := w.Store.Reminders(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Print("reminders: ", err)
		}
		return time.Now().Add(firstWait)
	}
	for _, r := range all {
		now := time.Now()
		if ctx.Err() != nil {
			return next
		}
		if r.At.IsZero() {
			if now.Sub(r.Last) > keepOver {
				w.Store.DeleteReminder(ctx, r.ID)
			}
			continue
		}
		last := w.tries[r.ID]
		if r.At.After(now) || last.next.After(now) {
			sooner(later(r.At, last.next))
			continue
		}
		if last.got.IsZero() {
			text := r.Text
			if !r.Plain {
				text = "Reminder: " + text
			}
			if now.Sub(r.At) > 5*time.Minute {
				text += "\n(This was due " + day(r.At, now) + ".)"
			}
			if last.talk, err = w.Say(ctx, r.Talk, text); err == nil {
				last.got = time.Now()
			}
		}
		if !last.got.IsZero() {
			done := r
			done.Last, done.At, done.Talk = last.got, r.Repeat.Next(r.At, last.got), last.talk
			if err = w.Store.ChangeReminder(ctx, done); err == nil && !done.At.IsZero() {
				sooner(done.At)
			}
		}
		if err == nil || errors.Is(err, core.ErrNotFound) { // or the person has cancelled it meanwhile
			delete(w.tries, r.ID)
			err = nil
			continue
		}
		if ctx.Err() != nil {
			return next
		}
		if last.wait == 0 { // once is enough for the log
			log.Printf("reminder %d has to wait: %v", r.ID, err)
		}
		last.wait = min(max(firstWait, 2*last.wait), mostWait)
		last.next = time.Now().Add(last.wait)
		w.tries[r.ID] = last
		sooner(last.next)
	}
	return next
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Timer is the Alarm of this program itself. It stops while the machine sleeps, and doesn't see when
// somebody sets the clock. Then the reminder comes when the worker looks anyway.
type Timer struct {
	rings chan struct{}
	timer *time.Timer
}

func NewTimer() *Timer { return &Timer{rings: make(chan struct{}, 1)} }

func (t *Timer) Rings() <-chan struct{} { return t.rings }

func (t *Timer) Set(_ context.Context, at time.Time) error {
	if t.timer != nil {
		t.timer.Stop()
	}
	if !at.IsZero() {
		t.timer = time.AfterFunc(time.Until(at), func() { Ring(t.rings) })
	}
	return nil
}

// Ring wakes whoever waits. If nobody does, the next one who does gets it.
func Ring(c chan<- struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
