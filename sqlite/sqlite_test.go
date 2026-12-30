package sqlite

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

func openTest(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestContract(t *testing.T) {
	coretest.Memory(t, openTest(t, filepath.Join(t.TempDir(), "odd name?#%", "notes.db")))
}

// The server and the command line open the same file at the same time.
func TestTwoWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	var wg sync.WaitGroup
	for range 2 {
		db := openTest(t, path)
		wg.Go(func() {
			for range 50 {
				if _, err := db.Save(t.Context(), core.Note{Text: "lamp", At: time.Now()}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	notes, err := openTest(t, path).Search(t.Context(), "lamp", 1000)
	if err != nil || len(notes) != 100 {
		t.Fatalf("got %d notes, %v, want 100", len(notes), err)
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	db := openTest(t, filepath.Join(dir, "notes.db"))
	backups := filepath.Join(dir, "backups")
	os.Mkdir(backups, 0o700)
	os.WriteFile(filepath.Join(backups, "a.db"), nil, 0o600) // not ours, so it must stay
	var last string
	for i := range 4 {
		if _, err := db.Save(t.Context(), core.Note{Text: fmt.Sprint("lamp ", i), At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		var err error
		if last, err = db.Backup(t.Context(), backups, 2); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // names have a millisecond in them
	}
	files, err := os.ReadDir(backups)
	if err != nil || len(files) != 3 || files[0].Name() != "a.db" {
		t.Fatalf("got %d files, %v, want a.db and the newest 2", len(files), err)
	}
	notes, err := openTest(t, last).Search(t.Context(), "lamp", 10)
	if err != nil || len(notes) != 4 {
		t.Fatalf("the copy has %d notes, %v, want 4", len(notes), err)
	}
}

func TestRefusesNewerFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	db := openTest(t, path)
	if _, err := db.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), path); err == nil {
		t.Fatal("opened a file from a newer version of the program")
	}
}
