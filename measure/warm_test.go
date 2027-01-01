package measure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// What does the handbook cost? It is to read: how much the server had to read for a message, and how much it still knew from
// the one before. What stands beside a message is new each time, and everything in front of it has to be known already, also
// after somebody has changed a line of a page.
// llama.cpp says that. Another server may not, and then only the seconds are there.
func TestWarm(t *testing.T) {
	model(t)
	listens := &timings{RoundTripper: http.DefaultTransport}
	http.DefaultClient.Transport = listens
	defer func() { http.DefaultClient.Transport = nil }()
	for _, with := range []bool{false, true} {
		warm(t, with, func(what string, began time.Time) {
			fmt.Printf("== handbook %-5t  %4.1f s, %5.0f tokens to read, %5.0f known already: %s\n", with, time.Since(began).Seconds(), listens.read, listens.knew, what)
			listens.read, listens.knew = 0, 0
		})
	}
}

// warm has two conversations, and somebody changes a page in the second one.
func warm(t *testing.T, with bool, after func(what string, began time.Time)) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/handbook")); err != nil {
		t.Fatal(err)
	}
	var used []string
	a, _, _ := own(t, &used)
	give(t, a, true)
	if with {
		a.Tools = append(a.Tools, reading(dir, &used))
	}
	for i, m := range []struct{ talk, text, what string }{
		{"1", "good evening", "the first conversation"},
		{"2", "good evening", "a new one"},
		{"2", "what is the service for orders written in?", "the next message, with lines beside it"},
		{"2", "what is the front page of the shop written in?", "the next one, after a page has changed"},
		{"2", "thank you", "the next one, with nothing beside it"},
	} {
		if i == 3 {
			change(t, filepath.Join(dir, "shop.md"))
		}
		began := time.Now()
		if _, err := a.Reply(t.Context(), core.Input{Text: m.text, At: began, Talk: m.talk, Key: fmt.Sprint(with, i)}); err != nil {
			t.Fatal(err)
		}
		after(m.what, began)
	}
}

// The same without a model: what is sent begins with all that was sent before, and the rules and the tools never change.
func TestWarmStays(t *testing.T) {
	var saw []core.Prompt
	stand = coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		saw = append(saw, p)
		return core.Message{Role: core.FromModel, Text: "In Go."}, nil
	})
	defer func() { stand = nil }()
	warm(t, true, func(string, time.Time) {})
	front := func(p core.Prompt) string {
		tools, _ := json.Marshal(p.Tools)
		return p.System + string(tools)
	}
	for i, p := range saw {
		if front(p) != front(saw[0]) {
			t.Errorf("message %d has other rules or tools", i)
		}
		if i > 1 && !reflect.DeepEqual(p.Messages[:len(saw[i-1].Messages)], saw[i-1].Messages) {
			t.Errorf("before message %d, something has changed", i)
		}
	}
	last := saw[len(saw)-1].Messages
	for i, want := range []string{"", "The web shop has two parts", "The web shop now has two parts", ""} {
		if got := last[2*i].Text; want == "" && strings.Contains(got, "handbook") || !strings.Contains(got, want) {
			t.Errorf("message %d: %q", i, got)
		}
	}
	if strings.Contains(saw[0].System, "web shop") {
		t.Error("lines of the handbook stand in front of the conversation")
	}
}

func change(t *testing.T, page string) {
	text, err := os.ReadFile(page)
	if err == nil {
		err = os.WriteFile(page, bytes.Replace(text, []byte("has two parts"), []byte("now has two parts"), 1), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// timings listens to what a server says about its work.
type timings struct {
	http.RoundTripper
	read, knew float64
}

func (l *timings) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := l.RoundTripper.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(body))
	var said struct {
		Timings struct {
			Read float64 `json:"prompt_n"`
			Knew float64 `json:"cache_n"`
		}
	}
	if json.Unmarshal(body, &said) == nil {
		l.read += said.Timings.Read
		l.knew += said.Timings.Knew
	}
	return res, err
}
