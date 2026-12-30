// Package postgres keeps notes in PostgreSQL. It implements core.Memory,
// and it is a module of its own so that the starter does not depend on it.
package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/vahan-sahakyan/fewparts/core"
)

const schema = `CREATE TABLE IF NOT EXISTS notes (
	id     bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	text   text        NOT NULL,
	pinned boolean     NOT NULL,
	at     timestamptz NOT NULL,
	key    text        UNIQUE
);
ALTER TABLE notes ADD COLUMN IF NOT EXISTS key text UNIQUE; -- tables from before there was a key
CREATE INDEX IF NOT EXISTS notes_words ON notes USING gin (to_tsvector('english', text));`

type DB struct{ pool *pgxpool.Pool }

func Open(ctx context.Context, url string) (*DB, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, err
	}
	return &DB{pool}, nil
}

func (d *DB) Close()                         { d.pool.Close() }
func (d *DB) Ping(ctx context.Context) error { return d.pool.Ping(ctx) }

func (d *DB) Save(ctx context.Context, n core.Note) (id int64, err error) {
	err = d.pool.QueryRow(ctx, `INSERT INTO notes (text, pinned, at, key) VALUES ($1, $2, $3, NULLIF($4, ''))
		ON CONFLICT (key) DO UPDATE SET key = EXCLUDED.key RETURNING id`, n.Text, n.Pinned, n.At, n.Key).Scan(&id)
	return id, err
}

func (d *DB) Search(ctx context.Context, question string, limit int) ([]core.Note, error) {
	return d.query(ctx, `SELECT id, text, pinned, at, coalesce(key, '') FROM notes, websearch_to_tsquery('english', $1) q
		WHERE to_tsvector('english', text) @@ q
		ORDER BY ts_rank(to_tsvector('english', text), q) DESC, id LIMIT $2`,
		strings.Join(core.Words(question), " OR "), limit)
}

func (d *DB) Pinned(ctx context.Context) ([]core.Note, error) {
	return d.query(ctx, "SELECT id, text, pinned, at, coalesce(key, '') FROM notes WHERE pinned ORDER BY id")
}

func (d *DB) query(ctx context.Context, q string, args ...any) ([]core.Note, error) {
	rows, err := d.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[core.Note])
}

func (d *DB) Delete(ctx context.Context, id int64) error {
	tag, err := d.pool.Exec(ctx, "DELETE FROM notes WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		err = core.ErrNotFound
	}
	return err
}
