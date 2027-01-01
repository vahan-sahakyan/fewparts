package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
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
	for _, name := range []string{"FEWPARTS_DB", "FEWPARTS_CHECKS", "EMBED_URL", "TELEGRAM_TOKEN", "TOOL_CALLS", "KEEP_SAID", "LOG_DAYS"} {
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
		if tools != 7 { // remember, find, forget, status, chart, help and more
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

	say := func(text string) string { t.Helper(); return say(t, text) }
	say("/remember the lamp is blue")
	if got := say("what do you have memorized?"); !strings.HasPrefix(got, "From /find:\nIn memory: 1 saved, 0 pinned, and 0 that you told me in conversation.\n[1] ") || !strings.HasSuffix(got, "the lamp is blue\n\nThat is all.") {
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

// say runs the whole program for one message.
func say(t *testing.T, text string) string {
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

// Commands are off until somebody switches them on and says as whom. This program's own user is no answer to that.
func TestCommandsSettings(t *testing.T) {
	for _, name := range []string{"FEWPARTS_CHECKS", "EMBED_URL", "TELEGRAM_TOKEN", "DRIVER_URL", "MODEL_URL", "LOG_DAYS", "HANDS", "HANDS_KEY", "COMMANDS"} {
		t.Setenv(name, "")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FEWPARTS_DB", filepath.Join(home, "memory.db"))
	os.WriteFile(filepath.Join(home, "ssh"), []byte("#!/bin/sh\nfor last; do :; done\necho \"[$last]\"\n"), 0o755) // this ssh only shows what it got
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	t.Setenv("HANDS", "lab@127.0.0.1")
	if got := say(t, "/run id"); !strings.HasPrefix(got, "I don't know /run.") {
		t.Errorf("got %q", got)
	}
	t.Setenv("COMMANDS", "on")
	if got := say(t, "/run id -u"); got != "[LC_ALL=C.UTF-8 'timeout' '-k' '2' '60.0' 'bash' '--norc' '-c' 'id -u']" {
		t.Errorf("got %q", got)
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, hands := range []string{"", "here", "lab", "@127.0.0.1", "-oProxyCommand=x@y", "root@127.0.0.1", me.Username + "@127.0.0.1", me.Username + "@elsewhere"} {
		t.Setenv("HANDS", hands)
		if err := run(t.Context(), []string{"say", "hi"}); err == nil || !strings.Contains(err.Error(), "COMMANDS needs HANDS") {
			t.Errorf("HANDS=%s: got %v", hands, err)
		}
	}
	if err := run(t.Context(), []string{"backup", filepath.Join(home, "backups")}); err != nil {
		t.Errorf("no backup because of a mistake elsewhere: %v", err)
	}
}

// The handbook is there when its folder is set, and its check says with an error that something has to be repaired.
func TestHandbook(t *testing.T) {
	for _, name := range []string{"FEWPARTS_CHECKS", "EMBED_URL", "TELEGRAM_TOKEN", "SLACK_BOT_TOKEN", "DRIVER_URL", "MODEL_URL", "LOG_DAYS", "COMMANDS", "HANDBOOK"} {
		t.Setenv(name, "")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FEWPARTS_DB", filepath.Join(home, "memory.db"))
	dir := filepath.Join(home, "handbook")
	os.Mkdir(dir, 0o755)
	page := filepath.Join(dir, "oven.md")
	os.WriteFile(page, []byte("Use when it is about baking.\nTrue on 2026-01-02.\n\nIt is hot."), 0o644)
	if got := say(t, "/handbook oven"); !strings.HasPrefix(got, "I don't know /handbook.") {
		t.Errorf("without the setting: %q", got)
	}
	t.Setenv("HANDBOOK", dir)
	if got := say(t, "/handbook_oven"); !strings.HasSuffix(got, "It is hot.") {
		t.Errorf("got %q", got)
	}
	if got := say(t, "/help"); !strings.Contains(got, "Pages in the handbook: 1. They are about oven.") {
		t.Errorf("help: %q", got)
	}
	for _, args := range [][]string{{"handbook"}, {"handbook", dir}} {
		if err := run(t.Context(), args); err != nil {
			t.Errorf("%q: %v", args, err)
		}
	}
	os.WriteFile(page, []byte("Use when it is about baking.\n\nIt is hot."), 0o644)
	if err := run(t.Context(), []string{"handbook", dir}); err == nil {
		t.Error("a page without a day is fine")
	}
}

// What the person forgets is in no file any more. Only the backups keep it, until they are too old.
func TestConversations(t *testing.T) {
	for _, name := range []string{"FEWPARTS_CHECKS", "EMBED_URL", "TELEGRAM_TOKEN", "KEEP_SAID", "DRIVER_URL", "MODEL_URL", "LOG_DAYS"} {
		t.Setenv(name, "")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FEWPARTS_DB", filepath.Join(home, "data", "memory.db"))
	dir := filepath.Join(home, "data", "conversations")
	logged := func() string {
		t.Helper()
		var all string
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, f := range files {
			text, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			all += string(text)
		}
		return all
	}

	say(t, "/remember the lamp is in the attic")
	if _, err := os.Stat(dir); err == nil {
		t.Error("it keeps conversations, and nobody asked for that")
	}
	t.Setenv("LOG_DAYS", "forever")
	say(t, "/remember the fern is in the kitchen")
	say(t, "where is the lamp?")
	say(t, "/find attic")
	if got := logged(); strings.Count(got, "attic") < 2 || strings.Count(got, "\n") != 3 {
		t.Errorf("got %s", got)
	}
	t.Setenv("LOG_DAYS", "") // switched off, but it still forgets
	if got := say(t, "/forget_1"); got != "Forgotten: 1. The kept conversations lost 2 of their messages with it." {
		t.Errorf("got %q", got)
	}
	if got := logged(); strings.Contains(got, "attic") || !strings.Contains(got, "kitchen") {
		t.Errorf("got %s", got)
	}
	if got := say(t, "/forget_1"); got != "There is no 1 in memory." {
		t.Errorf("got %q", got)
	}
	t.Setenv("LOG_DAYS", "a week")
	if err := run(t.Context(), []string{"say", "hi"}); err == nil || !strings.Contains(err.Error(), "LOG_DAYS") {
		t.Errorf("got %v", err)
	}
}

// Reading the web is off until somebody switches it on, and then it stays away from home.
func TestReadSetting(t *testing.T) {
	for _, name := range []string{"FEWPARTS_CHECKS", "EMBED_URL", "TELEGRAM_TOKEN", "DRIVER_URL", "MODEL_URL", "LOG_DAYS", "COMMANDS", "READ_WEB", "CHROMIUM"} {
		t.Setenv(name, "")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FEWPARTS_DB", filepath.Join(home, "memory.db"))
	came := false
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { came = true }))
	defer s.Close()
	if got := say(t, "/read "+s.URL); !strings.HasPrefix(got, "I don't know /read.") {
		t.Errorf("got %q", got)
	}
	t.Setenv("READ_WEB", "on")
	if got := say(t, "/read "+s.URL); !strings.Contains(got, "the home network") || came {
		t.Errorf("got %q, and it came there: %v", got, came)
	}
	if got := say(t, "/help"); !strings.Contains(got, "/read - Read a web page") {
		t.Errorf("got %q", got)
	}
}
