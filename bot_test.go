package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core"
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

// Without an owner the bot must not start, because then it would not know whom to refuse.
func TestBotNeedsOwner(t *testing.T) {
	t.Setenv("TELEGRAM_TOKEN", "12345:abc")
	for _, owner := range []string{"", "0", "-5", "me"} {
		t.Setenv("TELEGRAM_OWNER", owner)
		if _, err := startBot(t.Context(), &core.Agent{}, nil); err == nil {
			t.Errorf("owner %q: the bot started", owner)
		}
	}
}
