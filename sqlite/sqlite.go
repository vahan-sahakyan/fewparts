// Package sqlite keeps memory in one SQLite file. It implements core.Memory, core.Talks
// and remind.Store.
package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	_ "modernc.org/sqlite" // SQLite in plain Go, so no C compiler is needed
)

// Each entry moves the schema one version up. Add new ones at the end, never edit old ones.
var migrations = []string{
	`CREATE TABLE notes (
		id     INTEGER PRIMARY KEY AUTOINCREMENT,
		text   TEXT    NOT NULL,
		pinned INTEGER NOT NULL,
		at     INTEGER NOT NULL
	);
	CREATE VIRTUAL TABLE notes_fts USING fts5(text, content='notes', content_rowid='id', tokenize='porter unicode61');
	CREATE TRIGGER notes_insert AFTER INSERT ON notes BEGIN
		INSERT INTO notes_fts(rowid, text) VALUES (new.id, new.text);
	END;
	CREATE TRIGGER notes_delete AFTER DELETE ON notes BEGIN
		INSERT INTO notes_fts(notes_fts, rowid, text) VALUES ('delete', old.id, old.text);
	END;`,
	`ALTER TABLE notes ADD COLUMN key TEXT;
	CREATE UNIQUE INDEX notes_key ON notes(key);`,
	// Notes became one kind of item. The search index names the table that it is for, so it is made again.
	`ALTER TABLE notes ADD COLUMN kind TEXT NOT NULL DEFAULT 'note';
	UPDATE notes SET kind = 'pinned' WHERE pinned;
	ALTER TABLE notes DROP COLUMN pinned;
	ALTER TABLE notes RENAME TO items;
	CREATE INDEX items_kind ON items(kind, at);
	DROP TRIGGER notes_insert;
	DROP TRIGGER notes_delete;
	DROP TABLE notes_fts;
	CREATE VIRTUAL TABLE items_fts USING fts5(text, content='items', content_rowid='id', tokenize='porter unicode61');
	CREATE TRIGGER items_insert AFTER INSERT ON items BEGIN
		INSERT INTO items_fts(rowid, text) VALUES (new.id, new.text);
	END;
	CREATE TRIGGER items_delete AFTER DELETE ON items BEGIN
		INSERT INTO items_fts(items_fts, rowid, text) VALUES ('delete', old.id, old.text);
	END;
	INSERT INTO items_fts(items_fts) VALUES ('rebuild');`,
	"CREATE TABLE vectors (id INTEGER PRIMARY KEY, made_by TEXT NOT NULL, vector BLOB NOT NULL);" +
		"CREATE TRIGGER vectors_delete AFTER DELETE ON items BEGIN DELETE FROM vectors WHERE id = old.id; END;",
	// Reminders were items, and an item can't change. They keep their numbers.
	`CREATE TABLE reminders (
		id     INTEGER PRIMARY KEY AUTOINCREMENT,
		text   TEXT    NOT NULL,
		at     INTEGER,                   -- the next time. NULL: it is over
		repeat TEXT    NOT NULL DEFAULT '', -- see remind.Repeat
		last   INTEGER,                   -- when the person got it
		key    TEXT    UNIQUE
	);
	INSERT INTO reminders (id, text, at, key) SELECT id, text, at, key FROM items WHERE kind = 'reminder';
	INSERT INTO reminders (id, text, last, key) SELECT id, text, at, key FROM items WHERE kind = 'reminded';
	DELETE FROM items WHERE kind IN ('reminder', 'reminded');`,
	"CREATE TABLE examples (kind INTEGER NOT NULL, text TEXT NOT NULL, made_by TEXT NOT NULL, vector BLOB NOT NULL, PRIMARY KEY (kind, text));",
	`CREATE TABLE talks (
		id    TEXT PRIMARY KEY,
		state BLOB NOT NULL,    -- only package core can read it
		at    INTEGER NOT NULL
	);
	ALTER TABLE reminders ADD COLUMN talk TEXT NOT NULL DEFAULT ''; -- where it was set
	ALTER TABLE items ADD COLUMN talk TEXT NOT NULL DEFAULT '';`, // see core.Item
	"ALTER TABLE reminders ADD COLUMN plain INTEGER NOT NULL DEFAULT 0;", // see remind.Reminder
}

// back undoes what came after schema version 7, for an older program, because that one refuses a file that is
// newer than itself.
const (
	backFrom = 8
	back     = "ALTER TABLE reminders DROP COLUMN plain; PRAGMA user_version = 7;"
)

// Back makes the file fit the program from before. No other program may have it open.
func Back(ctx context.Context, path string) error {
	db, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	if len(migrations) != backFrom {
		return fmt.Errorf("there is no way back from schema version %d", len(migrations))
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, back); err != nil {
		return err
	}
	return tx.Commit()
}

type DB struct {
	db *sql.DB

	// Meaning lets Search find an item by what it means, next to its words. It may be nil.
	Meaning core.Meaning
	Least   float64 // how near an item has to be, see core.Near. A test on your own texts shows a good number
}

// Open opens or creates the file and brings its schema up to date.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := open(path, "busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)", "secure_delete(ON)") // what is forgotten is overwritten
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &DB{db: db}, nil
}

func open(path string, pragmas ...string) (*sql.DB, error) {
	// Writers take the lock at the start, so two processes wait for each other.
	q := url.Values{"_txlock": {"immediate"}, "_pragma": pragmas}
	return sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
}

func migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("the file has schema version %d, but this program only knows %d", version, len(migrations))
	}
	for ; version < len(migrations); version++ {
		if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
			return fmt.Errorf("migration %d: %w", version+1, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) Close() error                   { return d.db.Close() }
func (d *DB) Ping(ctx context.Context) error { return d.db.PingContext(ctx) }

// Save stores an empty key as NULL. NULLs never conflict with each other.
func (d *DB) Save(ctx context.Context, i core.Item) (int64, error) {
	res, err := d.db.ExecContext(ctx, `INSERT INTO items (kind, text, at, talk, key) VALUES (?, ?, ?, ?, NULLIF(?, ''))
		ON CONFLICT (key) DO NOTHING`, i.Kind, i.Text, i.At.Unix(), i.Talk, i.Key)
	if err != nil {
		return 0, err
	}
	if added, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if added == 1 {
		return res.LastInsertId()
	}
	var id int64 // the key is known, so this item is already here
	err = d.db.QueryRowContext(ctx, "SELECT id FROM items WHERE key = ?", i.Key).Scan(&id)
	return id, err
}

const columns = "i.id, i.kind, i.text, i.at, i.talk"

func (d *DB) Search(ctx context.Context, question string, limit int, kinds ...string) ([]core.Item, error) {
	words := core.Words(question)
	if len(words) == 0 || len(kinds) == 0 {
		return nil, nil
	}
	if d.Meaning != nil {
		found, err := d.near(ctx, question, words, limit, kinds)
		if err == nil || ctx.Err() != nil {
			return found, err
		}
		log.Print("search by words only: ", err)
	}
	return d.byWords(ctx, words, limit, kinds)
}

func (d *DB) byWords(ctx context.Context, words []string, limit int, kinds []string) ([]core.Item, error) {
	in, args := oneOf(kinds)
	// Words holds only letters and digits, so quoting each one is enough.
	args = append([]any{`"` + strings.Join(words, `" OR "`) + `"`}, args...)
	return d.query(ctx, `SELECT `+columns+` FROM items_fts f JOIN items i ON i.id = f.rowid
		WHERE items_fts MATCH ? AND i.kind IN `+in+` ORDER BY bm25(items_fts) LIMIT ?`, append(args, limit)...)
}

func oneOf(kinds []string) (in string, args []any) {
	for _, k := range kinds {
		args = append(args, k)
	}
	return "(?" + strings.Repeat(", ?", len(kinds)-1) + ")", args
}

func (d *DB) List(ctx context.Context, kind string) ([]core.Item, error) {
	return d.query(ctx, "SELECT "+columns+" FROM items i WHERE kind = ? ORDER BY at, id", kind)
}

func (d *DB) query(ctx context.Context, q string, args ...any) ([]core.Item, error) {
	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []core.Item
	for rows.Next() {
		var i core.Item
		var at int64
		if err := rows.Scan(&i.ID, &i.Kind, &i.Text, &at, &i.Talk); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

func (d *DB) Delete(ctx context.Context, id int64) error {
	return d.one(ctx, "DELETE FROM items WHERE id = ?", id)
}

// Backup writes a checked copy into dir and keeps the newest few. It is safe while the program runs.
func (d *DB) Backup(ctx context.Context, dir string, keep int) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "backup-"+time.Now().UTC().Format("20060102-150405.000")+".db")
	tmp := path + ".tmp"
	defer os.Remove(tmp)
	if _, err := d.db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return "", err
	}
	if err := check(ctx, tmp); err != nil {
		return "", fmt.Errorf("the copy is damaged: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	old, err := filepath.Glob(filepath.Join(dir, "backup-*.db")) // only our own files, oldest first
	if err != nil {
		return "", err
	}
	for len(old) > keep {
		if err := os.Remove(old[0]); err != nil {
			return "", err
		}
		old = old[1:]
	}
	return path, nil
}

func check(ctx context.Context, path string) error {
	db, err := open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity_check: %s", result)
	}
	return nil
}
