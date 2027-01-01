package measure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/handbook"
)

// What does it cost to have the facts of the handbook in front of every conversation? It is to read: how much the server
// had to read for the first message of a conversation, and how much it still knew from the one before.
// llama.cpp says that. Another server may not, and then only the seconds are there.
func TestWarm(t *testing.T) {
	model(t)
	listens := &timings{RoundTripper: http.DefaultTransport}
	http.DefaultClient.Transport = listens
	defer func() { http.DefaultClient.Transport = nil }()

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/handbook")); err != nil {
		t.Fatal(err)
	}
	for _, with := range []bool{false, true} {
		var used []string
		a, _, _ := own(t, &used)
		give(t, a, true)
		if with {
			a.Tools = append(a.Tools, handbook.Handbook{Dir: dir})
		}
		for i, what := range []string{"the first conversation", "a new one", "a new one after a page has changed", "a new one after that"} {
			if i == 2 {
				if !with {
					break
				}
				change(t, filepath.Join(dir, "shop.md"))
			}
			listens.read, listens.knew = 0, 0
			began := time.Now()
			if _, err := a.Reply(t.Context(), core.Input{Text: "good evening", At: began, Talk: fmt.Sprint(i), Key: fmt.Sprint(with, i)}); err != nil {
				t.Fatal(err)
			}
			fmt.Printf("== handbook %-5t  %4.1f s, %5.0f tokens to read, %5.0f known already: %s\n", with, time.Since(began).Seconds(), listens.read, listens.knew, what)
		}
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
