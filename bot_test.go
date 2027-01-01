package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/remind"
)

func TestSetLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fewparts.env")
	os.WriteFile(path, []byte("FEWPARTS_TOKEN=a\nTELEGRAM_TOKEN=old\nTELEGRAM_TOKEN_NOTE=mine\nMODEL_URL=b"), 0o644)
	for range 2 { // the second time changes nothing
		if err := setLines(path, "TELEGRAM_TOKEN=new", "TELEGRAM_OWNER=42"); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(path)
	want := "FEWPARTS_TOKEN=a\nTELEGRAM_TOKEN_NOTE=mine\nMODEL_URL=b\nTELEGRAM_TOKEN=new\nTELEGRAM_OWNER=42\n"
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the token: %v, %v", info.Mode(), err)
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Errorf("a temporary file is left: %v", files)
	}
}

// Without an owner a bot must not start, because then it would not know whom to refuse.
func TestBotNeedsOwner(t *testing.T) {
	newAgent := func() *core.Agent { return &core.Agent{} }
	for _, name := range []string{"TELEGRAM_TOKEN", "TELEGRAM_OWNER", "SLACK_APP_TOKEN", "SLACK_BOT_TOKEN", "SLACK_OWNER"} {
		t.Setenv(name, "")
	}
	t.Setenv("TELEGRAM_TOKEN", "12345:abc")
	for _, owner := range []string{"", "0", "-5", "me"} {
		t.Setenv("TELEGRAM_OWNER", owner)
		if _, err := startBots(t.Context(), newAgent, nil); err == nil {
			t.Errorf("owner %q: the bot started", owner)
		}
	}
	t.Setenv("TELEGRAM_TOKEN", "")
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-1")
	t.Setenv("SLACK_OWNER", "U1")
	if _, err := startBots(t.Context(), newAgent, nil); err == nil {
		t.Error("without an app-level token, Slack started")
	}
	t.Setenv("SLACK_APP_TOKEN", "xapp-1")
	t.Setenv("SLACK_OWNER", "")
	if _, err := startBots(t.Context(), newAgent, nil); err == nil {
		t.Error("without an owner, Slack started")
	}
}

// With both, a reminder goes back to the one where it was set. With one of them, it goes there.
func TestWhereReminders(t *testing.T) {
	var mu sync.Mutex
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			got = append(got, "telegram")
			w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
		case strings.HasSuffix(r.URL.Path, "/chat.postMessage"):
			got = append(got, "slack")
			w.Write([]byte(`{"ok":true,"channel":"D1","ts":"1.2"}`))
		default:
			w.WriteHeader(503)
		}
	}))
	defer server.Close()
	for name, value := range map[string]string{"TELEGRAM_URL": server.URL, "TELEGRAM_OWNER": "42", "SLACK_URL": server.URL, "SLACK_APP_TOKEN": "xapp-1", "SLACK_OWNER": "U1"} {
		t.Setenv(name, value)
	}
	for _, tc := range []struct{ telegram, slack, want string }{{"1:a", "xoxb-1", "slack telegram telegram"}, {"1:a", "", "telegram telegram telegram"}, {"", "xoxb-1", "slack slack slack"}} {
		t.Setenv("TELEGRAM_TOKEN", tc.telegram)
		t.Setenv("SLACK_BOT_TOKEN", tc.slack)
		mu.Lock()
		got = nil
		mu.Unlock()
		worker := remind.NewWorker(noReminders{}, remind.NewTimer(), nil)
		stop, err := startBots(t.Context(), func() *core.Agent { return &core.Agent{} }, worker)
		if err != nil {
			t.Fatal(err)
		}
		for _, talk := range []string{"slack/D1/1.2", "telegram", ""} {
			if _, err := worker.Say(t.Context(), talk, "Reminder: water the fern"); err != nil {
				t.Errorf("%+v, %q: %v", tc, talk, err)
			}
		}
		stop()
		if all := strings.Join(got, " "); all != tc.want {
			t.Errorf("%+v: got %s", tc, all)
		}
	}
}

type noReminders struct{ remind.Store }

func (noReminders) Reminders(context.Context) ([]remind.Reminder, error) { return nil, nil }
