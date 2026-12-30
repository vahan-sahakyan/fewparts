// Package sqlite keeps notes in one SQLite file. It implements core.Memory.
package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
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
	// title is NULL until there is one. The search index is made again, with the title next to the text.
	`ALTER TABLE notes ADD COLUMN title TEXT;
	DROP TRIGGER notes_insert;
	DROP TRIGGER notes_delete;
	DROP TABLE notes_fts;
	CREATE VIRTUAL TABLE notes_fts USING fts5(text, title, content='notes', content_rowid='id', tokenize='porter unicode61');
	CREATE TRIGGER notes_insert AFTER INSERT ON notes BEGIN
		INSERT INTO notes_fts(rowid, text, title) VALUES (new.id, new.text, new.title);
	END;
	CREATE TRIGGER notes_delete AFTER DELETE ON notes BEGIN
		INSERT INTO notes_fts(notes_fts, rowid, text, title) VALUES ('delete', old.id, old.text, old.title);
	END;
	CREATE TRIGGER notes_title AFTER UPDATE OF title ON notes BEGIN
		INSERT INTO notes_fts(notes_fts, rowid, text, title) VALUES ('delete', old.id, old.text, old.title);
		INSERT INTO notes_fts(rowid, text, title) VALUES (new.id, new.text, new.title);
	END;
	INSERT INTO notes_fts(notes_fts) VALUES ('rebuild');`,
}

type DB struct{ db *sql.DB }

// Open opens or creates the file and brings its schema up to date.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := open(path, "busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &DB{db}, nil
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
func (d *DB) Save(ctx context.Context, n core.Note) (int64, error) {
	res, err := d.db.ExecContext(ctx, `INSERT INTO notes (text, pinned, at, key) VALUES (?, ?, ?, NULLIF(?, ''))
		ON CONFLICT (key) DO NOTHING`, n.Text, n.Pinned, n.At.Unix(), n.Key)
	if err != nil {
		return 0, err
	}
	if added, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if added == 1 {
		return res.LastInsertId()
	}
	var id int64 // the key is known, so this note is already here
	err = d.db.QueryRowContext(ctx, "SELECT id FROM notes WHERE key = ?", n.Key).Scan(&id)
	return id, err
}

func (d *DB) Search(ctx context.Context, question string, limit int) ([]core.Note, error) {
	words := core.Words(question)
	if len(words) == 0 {
		return nil, nil
	}
	// The person's own words count twice as much as the title.
	// Words holds only letters and digits, so quoting each one is enough.
	match := `"` + strings.Join(words, `" OR "`) + `"`
	return d.query(ctx, `SELECT n.id, n.text, n.pinned, n.at FROM notes_fts f JOIN notes n ON n.id = f.rowid
		WHERE notes_fts MATCH ? ORDER BY bm25(notes_fts, 2, 1) LIMIT ?`, match, limit)
}

func (d *DB) Pinned(ctx context.Context) ([]core.Note, error) {
	return d.query(ctx, "SELECT id, text, pinned, at FROM notes WHERE pinned ORDER BY id")
}

func (d *DB) Untitled(ctx context.Context, limit int) ([]core.Note, error) {
	return d.query(ctx, "SELECT id, text, pinned, at FROM notes WHERE title IS NULL ORDER BY id LIMIT ?", limit)
}

func (d *DB) SetTitle(ctx context.Context, id int64, title string) error {
	return one(d.db.ExecContext(ctx, "UPDATE notes SET title = ? WHERE id = ?", title, id))
}

func (d *DB) query(ctx context.Context, q string, args ...any) ([]core.Note, error) {
	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var notes []core.Note
	for rows.Next() {
		var n core.Note
		var at int64
		if err := rows.Scan(&n.ID, &n.Text, &n.Pinned, &at); err != nil {
			return nil, err
		}
		n.At = time.Unix(at, 0)
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

func (d *DB) Delete(ctx context.Context, id int64) error {
	return one(d.db.ExecContext(ctx, "DELETE FROM notes WHERE id = ?", id))
}

// one turns "nothing was changed" into ErrNotFound.
func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, core.ErrNotFound)
	}
	return nil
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
