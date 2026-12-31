package main

import (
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
