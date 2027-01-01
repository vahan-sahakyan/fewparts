package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/remind/remindtest"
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

func TestTalks(t *testing.T) {
	coretest.Talks(t, openTest(t, filepath.Join(t.TempDir(), "notes.db")))
}

func TestReminders(t *testing.T) {
	remindtest.Store(t, openTest(t, filepath.Join(t.TempDir(), "notes.db")))
}

// Reminders move into a table of their own, and back for an older program.
func TestThereAndBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	all := migrations
	defer func() { migrations = all }()
	migrations = all[:4]
	old := openTest(t, path)
	at := time.Unix(time.Now().Add(time.Hour).Unix(), 0)
	for _, i := range []core.Item{
		{Kind: core.Note, Text: "The lamp is new", At: at, Key: "n"},
		{Kind: "reminder", Text: "call mom", At: at, Key: "telegram:1"},
		{Kind: "reminded", Text: "drink water", At: at.Add(-2 * time.Hour), Key: "reminded:1"},
	} {
		if _, err := old.db.Exec("INSERT INTO items (kind, text, at, key) VALUES (?, ?, ?, ?)", i.Kind, i.Text, i.At.Unix(), i.Key); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()

	migrations = all
	db := openTest(t, path)
	if notes, err := db.Search(t.Context(), "lamp", 5, core.Note); err != nil || len(notes) != 1 || notes[0].Talk != "" {
		t.Errorf("after the change: %v, %v", notes, err)
	}
	got, err := db.Reminders(t.Context())
	if err != nil || len(got) != 2 || got[0].ID != 2 || got[0].Text != "call mom" || !got[0].At.Equal(at) || !got[0].Last.IsZero() ||
		got[1].Text != "drink water" || !got[1].At.IsZero() || !got[1].Last.Equal(at.Add(-2*time.Hour)) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if left, _ := db.List(t.Context(), "reminder"); len(left) != 0 {
		t.Errorf("still in memory: %v", left)
	}
	if id, err := db.AddReminder(t.Context(), remind.Reminder{Text: "again", At: at, Key: "telegram:1"}); err != nil || id != 2 {
		t.Errorf("a message from before came again: %d, %v", id, err)
	}
	if id, err := db.AddReminder(t.Context(), remind.Reminder{Text: "stretch", At: at, Repeat: "0 9 * * *"}); err != nil || id <= 3 {
		t.Errorf("the next number: %d, %v", id, err)
	}
	db.Close()

	if err := Back(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	migrations = all[:5]
	old = openTest(t, path)
	var back, tables int
	err = old.db.QueryRow(`SELECT (SELECT count(at) + count(last) FROM reminders), (SELECT count(*) FROM sqlite_master WHERE name IN ('talks', 'examples'))`).Scan(&back, &tables)
	if err != nil || back != 3 || tables != 0 {
		t.Errorf("back: %d times, %d tables, %v", back, tables, err)
	}
	var notes int // the older program searches and saves like this
	if _, err := old.db.Exec("INSERT INTO items (kind, text, at) VALUES ('note', 'another lamp', 1)"); err != nil {
		t.Error(err)
	}
	if err := old.db.QueryRow("SELECT count(*) FROM items_fts f JOIN items i ON i.id = f.rowid WHERE items_fts MATCH 'lamp' AND i.kind = 'note'").Scan(&notes); err != nil || notes != 2 {
		t.Errorf("back: %d notes, %v", notes, err)
	}
	old.Close()
	migrations = all
	if again, err := openTest(t, path).Reminders(t.Context()); err != nil || len(again) != 3 {
		t.Errorf("there again: %v, %v", again, err)
	}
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

func (wide) ID(core.TextKind) string { return "wide" }
func (wide) Vectors(_ context.Context, _ core.TextKind, texts ...string) (all [][]float32, _ error) {
	for i := range texts {
		v := make([]float32, 768)
		v[i%768] = 1
		all = append(all, v)
	}
	return all, nil
}

// The examples of the tools are made once, and not again after a restart.
func TestKeeping(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	db := openTest(t, path)
	coretest.Meaning(t, db.Keeping(&coretest.FakeMeaning{}))
	first, again := &counts{}, &counts{}
	pick := &core.ByMeaning{Meaning: first, Examples: db.Keeping(first)}
	if err := pick.Warm(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = openTest(t, path)
	pick = &core.ByMeaning{Meaning: again, Examples: db.Keeping(again)}
	if err := pick.Warm(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if first.texts < 20 || again.texts > 2 {
		t.Errorf("%d texts for the first start, and %d for the second", first.texts, again.texts)
	}
	other := &counts{FakeMeaning: coretest.FakeMeaning{Name: "another"}}
	v, err := db.Keeping(other).Vectors(t.Context(), core.Question, "thank you very much", "new", "thank you very much")
	if err != nil || other.texts != 3 || core.Near(v[0], v[2]) < 0.99 || core.Near(v[0], v[1]) > 0.5 {
		t.Errorf("another model made %d of 3, %v", other.texts, err)
	}
}

type counts struct {
	coretest.FakeMeaning
	texts int
}

func (c *counts) Vectors(ctx context.Context, kind core.TextKind, texts ...string) ([][]float32, error) {
	c.texts += len(texts)
	return c.FakeMeaning.Vectors(ctx, kind, texts...)
}

// What was deleted is not in the file any more either.
func TestReallyGone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	db := openTest(t, path)
	const secret = "behind the green door"
	id, err := db.Save(t.Context(), core.Item{Kind: core.Note, Text: secret, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	long := []byte(strings.Repeat(secret+" ", 1000))
	db.SaveTalk(t.Context(), "a", nil, long)
	db.SaveTalk(t.Context(), "a", long, []byte("short"))
	if err := db.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if raw, err := os.ReadFile(path); err != nil || strings.Contains(string(raw), secret) {
		t.Errorf("it is still in the file, %v", err)
	}
}
