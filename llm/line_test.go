package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// fake is a model server that can be asleep: then it takes connections and says nothing, like the end of a tunnel.
type fake struct {
	*httptest.Server
	asleep, slow atomic.Bool
	mute         atomic.Bool // it only thinks
	asked        atomic.Int32
}

func serve(t *testing.T, id string) *fake {
	f := &fake{}
	done := make(chan struct{})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wait := func(how *atomic.Bool) {
			for how.Load() {
				select {
				case <-r.Context().Done():
					return
				case <-done:
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}
		wait(&f.asleep)
		if r.URL.Path == "/v1/models" {
			json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": id}}})
			return
		}
		f.asked.Add(1)
		wait(&f.slow)
		if f.mute.Load() {
			w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":""}}]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "I am " + id}}}})
	}))
	t.Cleanup(func() { close(done); f.CloseClientConnections(); f.Close() })
	return f
}

// quick makes the waits short, and they stay so: a look at a server can still read them after a test.
var quick = sync.OnceFunc(func() {
	knock, listen, rest = 100*time.Millisecond, 20*time.Millisecond, 300*time.Millisecond
})

func TestLine(t *testing.T) {
	quick()
	big, small := serve(t, "/models/big-Q4.gguf"), serve(t, "small")
	l := &Line{Servers: []Server{{Client: Client{URL: big.URL + "/v1", Timeout: 5 * time.Second}, Drives: true, Room: 9000},
		{Client: Client{URL: small.URL + "/v1", Timeout: 5 * time.Second}}}}
	coretest.Model(t, l)
	hello := core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "Hi"}}}
	now := func(want string) core.Model {
		t.Helper()
		began := time.Now()
		m, traits := l.Now(t.Context())
		if traits.Name != want || traits.Drives != (want == "big-Q4") || traits.Drives != (traits.Room == 9000) || time.Since(began) > time.Second {
			t.Errorf("got %+v after %v, want %s", traits, time.Since(began), want)
		}
		return m
	}
	now("big-Q4")

	big.asleep.Store(true)
	now("small")
	if got := strings.Join(l.Lines(t.Context()), "\n"); got != "Model big-Q4: out of reach.\nModel small: answers now, and the program picks the tools for it." {
		t.Errorf("got %q", got)
	}
	big.asleep.Store(false)
	m := now("big-Q4")

	// It falls asleep in the middle of an answer.
	big.slow.Store(true)
	go func() { time.Sleep(50 * time.Millisecond); big.asleep.Store(true) }()
	began := time.Now()
	if _, err := m.Next(t.Context(), hello); err == nil || time.Since(began) > 2*time.Second {
		t.Errorf("got %v after %v, want an error long before the timeout", err, time.Since(began))
	}
	big.asleep.Store(false)
	big.slow.Store(false)
	now("small") // it is there again, but it rests
	if got := l.Lines(t.Context()); !strings.Contains(got[0], "a break") || !strings.Contains(got[1], "answers now") {
		t.Errorf("got %q", got)
	}
	time.Sleep(rest)
	m = now("big-Q4")

	// It takes long, but it is there. So it may go on.
	big.slow.Store(true)
	go func() { time.Sleep(300 * time.Millisecond); big.slow.Store(false) }()
	if got, err := m.Next(t.Context(), hello); err != nil || !strings.Contains(got.Text, "big") {
		t.Errorf("got %q, %v", got.Text, err)
	}

	// The program stops. That is no fault of the server.
	big.slow.Store(true)
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	if _, err := m.Next(ctx, hello); err == nil {
		t.Error("no error")
	}
	big.slow.Store(false)
	now("big-Q4")

	// It only thinks. If a second try with the same message works, it gets the next one too.
	big.mute.Store(true)
	if _, err := m.Next(t.Context(), hello); !errors.Is(err, core.ErrNoAnswer) {
		t.Errorf("got %v", err)
	}
	now("small")
	big.mute.Store(false)
	if _, err := m.Next(t.Context(), hello); err != nil {
		t.Error(err)
	}
	now("big-Q4")

	big.asleep.Store(true)
	small.asleep.Store(true) // the last one gets its chance in any case
	now("small")
}
