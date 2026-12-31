package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChecksFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FEWPARTS_DB", "")
	t.Setenv("FEWPARTS_CHECKS", "")
	list := filepath.Join(home, ".config/fewparts-checks.json")
	os.MkdirAll(filepath.Dir(list), 0o755)

	if err := run(t.Context(), []string{"checks"}); err != nil {
		t.Errorf("without a list: %v", err)
	}
	for text, want := range map[string]string{
		`[{"name": "hello", "what": "Say hello.", "run": ["echo", "hi"]}]`:         "",
		`[{"name": "status", "what": "Say hello.", "run": ["echo", "hi"]}]`:        "/status",
		`[{"name": "remind", "what": "Say hello.", "run": ["echo", "hi"]}]`:        "/remind",
		`[{"name": "hello", "what": "Say hello.", "run": ["echo", "hi"], "x": 1}]`: "x",
	} {
		os.WriteFile(list, []byte(text), 0o600)
		for _, command := range [][]string{{"checks"}, {"say", "/help"}} {
			err := run(t.Context(), command)
			if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Errorf("%q with %s: got %v", command, text, err)
			}
		}
		if err := run(t.Context(), []string{"backup", filepath.Join(home, "backups")}); err != nil {
			t.Errorf("a backup with %s: %v", text, err)
		}
	}
	t.Setenv("FEWPARTS_CHECKS", list+"x")
	if err := run(t.Context(), []string{"checks"}); err == nil {
		t.Error("a list that isn't there: no error")
	}
}

// The whole program, with two model servers: a strong one that comes and goes, and a small one.
func TestTwoModels(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"FEWPARTS_DB", "FEWPARTS_CHECKS", "EMBED_URL", "TELEGRAM_TOKEN", "TOOL_CALLS", "KEEP_SAID"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	server := func(id string, answer func(last map[string]any, tools int) map[string]any) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": id}}})
				return
			}
			var in struct {
				Messages []map[string]any
				Tools    []any
			}
			json.NewDecoder(r.Body).Decode(&in)
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": answer(in.Messages[len(in.Messages)-1], len(in.Tools))}}})
		}))
	}
	strong := server("strong.gguf", func(last map[string]any, tools int) map[string]any {
		if tools != 6 { // remember, find, forget, status, help and more
			t.Errorf("the strong model got %d tools", tools)
		}
		if last["role"] != "tool" {
			return map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "1", "type": "function", "function": map[string]any{"name": "find", "arguments": "{}"}}}}
		}
		return map[string]any{"role": "assistant", "content": "That is all."}
	})
	defer strong.Close()
	small := server("small.gguf", func(_ map[string]any, tools int) map[string]any {
		if tools != 0 {
			t.Errorf("the small model got %d tools", tools)
		}
		return map[string]any{"role": "assistant", "content": "I am small."}
	})
	defer small.Close()
	t.Setenv("DRIVER_URL", strong.URL+"/v1")
	t.Setenv("MODEL_URL", small.URL+"/v1")

	say := func(text string) string {
		t.Helper()
		out, in, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		was := os.Stdout
		os.Stdout = in
		err = run(t.Context(), []string{"say", text})
		os.Stdout = was
		in.Close()
		got, _ := io.ReadAll(out)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(got))
	}
	say("/remember the lamp is blue")
	if got := say("what do you have memorized?"); !strings.HasPrefix(got, "That is all.\n\nFrom /find:\nIn memory: 1 saved, 0 pinned, and 0 that you just told me.\n[1] ") || !strings.HasSuffix(got, "the lamp is blue") {
		t.Errorf("got %q", got)
	}
	if got := say("/status"); !strings.Contains(got, "Model strong: answers now, and it calls the tools itself.\nModel small: ready") {
		t.Errorf("got %q", got)
	}
	strong.Close()
	if got := say("how are you today?"); !strings.HasPrefix(got, "I am small.") {
		t.Errorf("got %q", got)
	}
	if got := say("/help"); !strings.Contains(got, "I run in fewparts, a harness for language models, ") || !strings.Contains(got, "out of reach.\nModel small: answers now") {
		t.Errorf("got %q", got)
	}
}
