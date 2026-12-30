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
				if _, err := db.Save(t.Context(), core.Item{Kind: core.Note, Text: "lamp", At: time.Now()}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	notes, err := openTest(t, path).Search(t.Context(), "lamp", 1000, core.Note)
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
		if _, err := db.Save(t.Context(), core.Item{Kind: core.Note, Text: fmt.Sprint("lamp ", i), At: time.Now()}); err != nil {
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
	notes, err := openTest(t, last).Search(t.Context(), "lamp", 10, core.Note)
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

// A file from the time when this program only kept notes keeps them all, and finds them.
func TestOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	all := migrations
	migrations = all[:2]
	old, err := Open(t.Context(), path)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO notes (text, pinned, at) VALUES ('The spare key is under the flowerpot', 0, 5)",
		"INSERT INTO notes (text, pinned, at) VALUES ('Buy lamp oil', 0, 6)",
		"INSERT INTO notes (text, pinned, at, key) VALUES ('My cat is called Miso', 1, 7, 'telegram:1')",
		"DELETE FROM notes WHERE id = 2",
	} {
		if _, err := old.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	db := openTest(t, path)
	if got, err := db.Search(t.Context(), "keys flowerpot cat", 5, core.Note); err != nil || len(got) != 1 || got[0].ID != 1 || got[0].At.Unix() != 5 {
		t.Errorf("notes: got %v, %v", got, err)
	}
	if got, err := db.List(t.Context(), core.Pinned); err != nil || len(got) != 1 || got[0].ID != 3 || got[0].Text != "My cat is called Miso" {
		t.Errorf("pinned: got %v, %v", got, err)
	}
	if id, err := db.Save(t.Context(), core.Item{Kind: core.Pinned, Text: "again", Key: "telegram:1"}); err != nil || id != 3 {
		t.Errorf("a key from before: got %d, %v", id, err)
	}
	if id, err := db.Save(t.Context(), core.Item{Kind: core.Note, Text: "The lamp is new"}); err != nil || id <= 3 {
		t.Errorf("the next number: got %d, %v, want a new one", id, err)
	}
	if err := db.Delete(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Search(t.Context(), "flowerpot lamp", 5, core.Note); err != nil || len(got) != 1 || got[0].Text != "The lamp is new" {
		t.Errorf("after a delete and a save: got %v, %v", got, err)
	}
	if _, err := db.db.ExecContext(t.Context(), "INSERT INTO items_fts(items_fts, rank) VALUES ('integrity-check', 1)"); err != nil {
		t.Errorf("the search index does not fit the items: %v", err)
	}
}
