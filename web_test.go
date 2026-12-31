package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/tools"
)

func TestHTTP(t *testing.T) {
	ok := func(context.Context) error { return nil }
	memory := &coretest.FakeMemory{}
	agent := &core.Agent{Memory: memory, Tools: []core.Tool{tools.Remember{Memory: memory}, tools.Find{Memory: memory, Kinds: []string{core.Note}}}}
	srv := httptest.NewServer(handler(agent, "secret", ok))
	defer srv.Close()

	for _, step := range []struct {
		token, method, path, body string
		status                    int
		want                      string
	}{
		{"", "GET", "/healthz", "", 200, `"ok":true`},
		{"", "POST", "/say", `{"text":"hi"}`, 401, "token"},
		{"wrong", "POST", "/say", `{"text":"hi"}`, 401, "token"},
		{"secret", "POST", "/say", `{"text":"Remember the spare key is under the flowerpot","key":"1"}`, 200, `{"reply":"Saved as 1.`},
		{"secret", "POST", "/say", `{"text":"Remember the spare key is under the flowerpot","key":"1"}`, 200, `{"reply":"Saved as 1.`},
		{"secret", "POST", "/say", `{"text":" "}`, 200, "plain text"},
		{"secret", "POST", "/say", `{"text":`, 400, "bad JSON"},
		{"secret", "POST", "/say", `{"text":"` + strings.Repeat("a", 70<<10) + `"}`, 400, "too large"},
		{"secret", "POST", "/say", `{"text":"/find spare keys"}`, 200, "flowerpot"},
		{"secret", "GET", "/say", "", 405, ""},
	} {
		req, _ := http.NewRequest(step.method, srv.URL+step.path, strings.NewReader(step.body))
		if step.token != "" {
			req.Header.Set("Authorization", "Bearer "+step.token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != step.status || !strings.Contains(string(body), step.want) {
			t.Errorf("%s %s: got %d %q, want %d with %q", step.method, step.path, res.StatusCode, body, step.status, step.want)
		}
	}
}

func TestChat(t *testing.T) {
	memory := &coretest.FakeMemory{}
	var out strings.Builder
	in := strings.NewReader("Remember the lamp is new\n/find lamp\n")
	if err := chat(t.Context(), &core.Agent{Memory: memory, Tools: []core.Tool{tools.Remember{Memory: memory}, tools.Find{Memory: memory, Kinds: []string{core.Note}}}}, in, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "> Saved as 1. Undo: /forget_1\n\n> [1] ") {
		t.Errorf("got %q", got)
	}
}
