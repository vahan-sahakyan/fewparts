package llm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func TestContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string
			Messages []message
		}
		json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer secret" ||
			in.Model != "small" || len(in.Messages) < 2 || in.Messages[0].Role != "system" {
			t.Errorf("bad request: %s %+v", r.URL.Path, in)
		}
		for i, m := range in.Messages[1:] {
			if m.Role != []string{"user", "assistant"}[i%2] {
				t.Errorf("message %d is from %s", i, m.Role)
			}
		}
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":" Hello \n"}}]}`))
	}))
	defer srv.Close()
	coretest.Model(t, Client{URL: srv.URL + "/v1", Name: "small", Key: "secret", Timeout: time.Second})
}

// Runs against a real server: MODEL_URL=http://127.0.0.1:8081/v1 go test ./llm
func TestRealServer(t *testing.T) {
	url := os.Getenv("MODEL_URL")
	if url == "" {
		t.Skip("MODEL_URL is not set")
	}
	coretest.Model(t, Client{URL: url, Name: os.Getenv("MODEL_NAME"), Key: os.Getenv("MODEL_KEY"), Timeout: 2 * time.Minute})
}

func TestFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"error status": {func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "loading model", 503) }, "loading model"},
		"not JSON":     {func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }, "invalid character"},
		"no answer":    {func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"choices":[]}`)) }, "empty answer"},
		"too slow":     {func(_ http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }, "deadline"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			_, err := Client{URL: srv.URL, Timeout: 100 * time.Millisecond}.Complete(t.Context(), "", "hi")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}
