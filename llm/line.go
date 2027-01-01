package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Server is one place in a Line.
type Server struct {
	Client
	Drives bool // see core.Traits
	Room   int
}

// Line is a line of model servers, the best one first. It implements core.Switch: a message goes to the first
// server that answers a short question right now. So the best one can be a laptop that sleeps and travels.
type Line struct {
	Servers []Server

	mu    sync.Mutex
	rests map[int]time.Time // who failed gets no messages until then
	names map[int]string    // what the servers say that they run
}

// These are short, because a person waits. They are variables for the tests.
var (
	knock  = 2 * time.Second // for the question whether a server is there
	listen = 5 * time.Second // how often to ask that while it works
	rest   = 2 * time.Minute
)

var errGone = errors.New("the model server is gone")

func (l *Line) Now(ctx context.Context) (core.Model, core.Traits) {
	for i, s := range l.Servers {
		last := i == len(l.Servers)-1 // nobody comes after it, so it gets its chance in any case
		if !last && l.resting(i) {
			continue
		}
		if err := l.reach(ctx, i); err == nil || last {
			return place{l, i}, core.Traits{Name: l.name(i), Drives: s.Drives, Room: s.Room}
		}
	}
	return nil, core.Traits{}
}

func (l *Line) Next(ctx context.Context, p core.Prompt) (core.Message, error) {
	m, _ := l.Now(ctx)
	if m == nil {
		return core.Message{}, errors.New("there is no model server")
	}
	return m.Next(ctx, p)
}

// Lines says who would answer now, and what is wrong with the others.
func (l *Line) Lines(ctx context.Context) []string {
	reached := make([]error, len(l.Servers))
	var wait sync.WaitGroup
	for i := range l.Servers {
		wait.Go(func() { reached[i] = l.reach(ctx, i) })
	}
	wait.Wait()
	var lines []string
	taken := false
	for i, s := range l.Servers {
		how := "the program picks the tools for it"
		if s.Drives {
			how = "it calls the tools itself"
		}
		state := "out of reach"
		switch {
		case reached[i] == nil && l.resting(i):
			state = "there, but it failed a moment ago and gets a break"
		case reached[i] == nil && !taken:
			state, taken = "answers now, and "+how, true
		case reached[i] == nil:
			state = "ready, if the one before it is gone"
		}
		lines = append(lines, fmt.Sprintf("Model %s: %s.", l.name(i), state))
	}
	return lines
}

func (l *Line) resting(i int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(l.rests[i])
}

func (l *Line) name(i int) string {
	if name := l.Servers[i].Name; name != "" {
		return name
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if name := l.names[i]; name != "" {
		return name
	}
	return fmt.Sprintf("number %d", i+1)
}

// reach asks a server for its list of models. That takes it no time, also while it works.
func (l *Line) reach(ctx context.Context, i int) error {
	ctx, cancel := context.WithTimeout(ctx, knock)
	defer cancel()
	s := l.Servers[i]
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(s.URL, "/")+"/models", nil)
	if err != nil {
		return err
	}
	if s.Key != "" {
		req.Header.Set("Authorization", "Bearer "+s.Key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("model server: %s", res.Status) // 503 while it loads
	}
	var out struct {
		Data []struct{ ID string }
	}
	if json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<20)).Decode(&out) == nil && len(out.Data) == 1 {
		name := out.Data[0].ID // often the path of a file
		name = strings.TrimSuffix(name[strings.LastIndexAny(name, `/\`)+1:], ".gguf")
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.names == nil {
			l.names = map[int]string{}
		}
		l.names[i] = name
	}
	return nil
}

// place is one server of a line, for the length of a message.
type place struct {
	line *Line
	i    int
}

// Next gives up early if the server goes away while it works. Without that, the person would wait for the whole
// timeout. A server that failed rests, so that the next messages don't wait for it too.
func (p place) Next(ctx context.Context, prompt core.Prompt) (core.Message, error) {
	working, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	more := p.i < len(p.line.Servers)-1
	if more {
		go func() {
			missed := 0
			for {
				select {
				case <-working.Done():
					return
				case <-time.After(listen):
				}
				if p.line.reach(working, p.i) == nil {
					missed = 0
				} else if missed++; missed == 2 {
					stop(errGone)
				}
			}
		}()
	}
	m, err := p.line.Servers[p.i].Client.Next(working, prompt)
	if err != nil && ctx.Err() == nil && !errors.Is(err, core.ErrNoAnswer) {
		if cause := context.Cause(working); cause != nil {
			err = cause
		}
		p.Rest(err)
	}
	return m, err
}

// Rest lets the next one in the line take over for a while. It implements core.Resting.
func (p place) Rest(why error) {
	if p.i == len(p.line.Servers)-1 {
		return // nobody is there to take over
	}
	log.Printf("model %s: %v. It rests for %v", p.line.name(p.i), why, rest)
	p.line.mu.Lock()
	defer p.line.mu.Unlock()
	if p.line.rests == nil {
		p.line.rests = map[int]time.Time{}
	}
	p.line.rests[p.i] = time.Now().Add(rest)
}

// Room is how many bytes a server with a context of so many tokens can read, see core.Agent. Some tokens stay free for the answer.
func Room(tokens int, drives bool) int {
	answer := 300
	if drives { // such a model may think first, and that takes the same room
		answer = tokens / 4
	}
	return (tokens - answer) * 5 / 2
}
