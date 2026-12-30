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
)

func TestHTTP(t *testing.T) {
	ok := func(context.Context) error { return nil }
	srv := httptest.NewServer(handler(core.Core{Memory: &coretest.FakeMemory{}}, "secret", ok))
	defer srv.Close()

	for _, step := range []struct {
		token, method, path, body string
		status                    int
		want                      string
	}{
		{"", "GET", "/healthz", "", 200, `"ok":true`},
		{"", "GET", "/notes?q=key", "", 401, "token"},
		{"wrong", "POST", "/notes", `{"text":"x"}`, 401, "token"},
		{"secret", "POST", "/notes", `{"text":"The spare key is under the flowerpot"}`, 200, `"id":1`},
		{"secret", "POST", "/notes", `{"text":" "}`, 400, "empty"},
		{"secret", "POST", "/notes", `{"text":`, 400, "bad JSON"},
		{"secret", "POST", "/notes", `{"text":"` + strings.Repeat("a", 70<<10) + `"}`, 400, "too large"},
		{"secret", "GET", "/notes?q=spare+keys", "", 200, "flowerpot"},
		{"secret", "GET", "/notes?q=nothing", "", 200, "[]"},
		{"secret", "POST", "/ask", `{"question":"Where is my key?"}`, 200, `"model_error":"no model is set up"`},
		{"secret", "DELETE", "/notes/1", "", 200, `"deleted":1`},
		{"secret", "DELETE", "/notes/1", "", 404, "no such note"},
		{"secret", "DELETE", "/notes/x", "", 404, "no such note"},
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
