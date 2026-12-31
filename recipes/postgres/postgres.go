// Package postgres keeps memory in PostgreSQL. It implements core.Memory,
// and it is a module of its own so that the starter does not depend on it.
package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/vahan-sahakyan/fewparts/core"
)

const schema = `CREATE TABLE IF NOT EXISTS items (
	id   bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	kind text        NOT NULL,
	text text        NOT NULL,
	at   timestamptz NOT NULL,
	key  text        UNIQUE
);
CREATE INDEX IF NOT EXISTS items_words ON items USING gin (to_tsvector('english', text));
CREATE INDEX IF NOT EXISTS items_kind ON items (kind, at);`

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

func (d *DB) Save(ctx context.Context, i core.Item) (id int64, err error) {
	err = d.pool.QueryRow(ctx, `INSERT INTO items (kind, text, at, key) VALUES ($1, $2, $3, NULLIF($4, ''))
		ON CONFLICT (key) DO UPDATE SET key = EXCLUDED.key RETURNING id`, i.Kind, i.Text, i.At, i.Key).Scan(&id)
	return id, err
}

const columns = "id, kind, text, at, coalesce(key, '')"

func (d *DB) Search(ctx context.Context, question string, limit int, kinds ...string) ([]core.Item, error) {
	return d.query(ctx, `SELECT `+columns+` FROM items, websearch_to_tsquery('english', $1) q
		WHERE to_tsvector('english', text) @@ q AND kind = ANY($2)
		ORDER BY ts_rank(to_tsvector('english', text), q) DESC, id LIMIT $3`,
		strings.Join(core.Words(question), " OR "), kinds, limit)
}

func (d *DB) List(ctx context.Context, kind string) ([]core.Item, error) {
	return d.query(ctx, "SELECT "+columns+" FROM items WHERE kind = $1 ORDER BY at, id", kind)
}

func (d *DB) query(ctx context.Context, q string, args ...any) ([]core.Item, error) {
	rows, err := d.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[core.Item])
}

func (d *DB) Delete(ctx context.Context, id int64) error {
	tag, err := d.pool.Exec(ctx, "DELETE FROM items WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		err = core.ErrNotFound
	}
	return err
}
