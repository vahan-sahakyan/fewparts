package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

func TestMeaning(t *testing.T) {
	db := openTest(t, filepath.Join(t.TempDir(), "a.db"))
	fake := &coretest.FakeMeaning{}
	db.Meaning, db.Least = fake, 0.4
	coretest.Memory(t, db) // everything that words find is still found

	db = openTest(t, filepath.Join(t.TempDir(), "b.db"))
	save := func(text string) (id int64) {
		id, err := db.Save(t.Context(), core.Item{Kind: core.Note, Text: text, At: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	search := func(question string) (ids []int64) {
		t.Helper()
		found, err := db.Search(t.Context(), question, 5, core.Note)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range found {
			ids = append(ids, i.ID)
		}
		return ids
	}
	key := save("Spare key: flowerpot") // before there was a model for it
	if got := search("I'm locked"); got != nil {
		t.Errorf("by words only: got %v", got)
	}
	db.Meaning, db.Least = fake, 0.4
	vet := save("Vet: near the park")
	save("The recipe needs lemon, cumin and one carrot, and the park is near") // shares two words, means something else
	if got := search("I'm locked"); !slices.Equal(got, []int64{key}) {
		t.Errorf("locked: got %v, want only %d", got, key)
	}
	if got := search("vet near the park"); len(got) == 0 || got[0] != vet {
		t.Errorf("vet: got %v, want %d first", got, vet)
	}
	calls := fake.Calls
	search("joke")
	if fake.Calls != calls+1 {
		t.Errorf("%d calls for one question, want 1, because the items have their vectors", fake.Calls-calls)
	}

	fake.Name = "another" // so all vectors are made again
	if got := search("sick"); !slices.Equal(got, []int64{vet}) {
		t.Errorf("after a change of model: got %v, want only %d", got, vet)
	}
	db.Delete(t.Context(), vet)
	if got := search("sick"); got != nil {
		t.Errorf("after a delete: got %v", got)
	}
	fake.Err = errors.New("stopped")
	if got := search("flowerpot"); !slices.Equal(got, []int64{key}) {
		t.Errorf("without the model: got %v, want %d by its word", got, key)
	}
}

func BenchmarkMeaning(b *testing.B) {
	db, err := Open(b.Context(), filepath.Join(b.TempDir(), "a.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.Meaning, db.Least = wide{}, 0.4
	for i := range 1000 {
		db.Save(b.Context(), core.Item{Kind: core.Note, Text: fmt.Sprint("lamp ", i)})
	}
	for b.Loop() {
		if _, err := db.Search(b.Context(), "lamp 7", 3, core.Note); err != nil {
			b.Fatal(err)
		}
	}
}

// wide makes vectors as long as those of a real model.
type wide struct{}

func (wide) ID() string { return "wide" }
func (wide) Vectors(_ context.Context, _ core.TextKind, texts ...string) (all [][]float32, _ error) {
	for i := range texts {
		v := make([]float32, 768)
		v[i%768] = 1
		all = append(all, v)
	}
	return all, nil
}
