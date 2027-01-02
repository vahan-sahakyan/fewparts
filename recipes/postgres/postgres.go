// Package postgres keeps memory in PostgreSQL. It implements core.Memory, core.Talks
// and remind.Store, and it is a module of its own so that the starter does not depend on it.
package postgres

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/remind"
)

const schema = `CREATE TABLE IF NOT EXISTS items (
	id   bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	kind text        NOT NULL,
	text text        NOT NULL,
	at   timestamptz NOT NULL,
	key  text        UNIQUE
);
CREATE INDEX IF NOT EXISTS items_words ON items USING gin (to_tsvector('english', text));
CREATE INDEX IF NOT EXISTS items_kind ON items (kind, at);
CREATE TABLE IF NOT EXISTS reminders (
	id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	text   text   NOT NULL,
	at     timestamptz,
	repeat text   NOT NULL,
	last   timestamptz,
	key    text   UNIQUE
);
ALTER TABLE reminders ADD COLUMN IF NOT EXISTS talk text NOT NULL DEFAULT '';
ALTER TABLE reminders ADD COLUMN IF NOT EXISTS plain boolean NOT NULL DEFAULT false;
ALTER TABLE items ADD COLUMN IF NOT EXISTS talk text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS talks (
	id    text        PRIMARY KEY,
	state bytea       NOT NULL,
	at    timestamptz NOT NULL
);`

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
	err = d.pool.QueryRow(ctx, `INSERT INTO items (kind, text, at, talk, key) VALUES ($1, $2, $3, $4, NULLIF($5, ''))
		ON CONFLICT (key) DO UPDATE SET key = EXCLUDED.key RETURNING id`, i.Kind, i.Text, i.At, i.Talk, i.Key).Scan(&id)
	return id, err
}

const columns = "id, kind, text, at, coalesce(key, ''), talk, 0::float8" // the last one is Near: this search has no closeness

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
	return d.one(ctx, "DELETE FROM items WHERE id = $1", id)
}

// null is what stands for a time that is not there.
func null(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (d *DB) AddReminder(ctx context.Context, r remind.Reminder) (id int64, err error) {
	err = d.pool.QueryRow(ctx, `INSERT INTO reminders (text, plain, at, repeat, last, talk, key) VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''))
		ON CONFLICT (key) DO UPDATE SET key = excluded.key RETURNING id`, r.Text, r.Plain, null(r.At), string(r.Repeat), null(r.Last), r.Talk, r.Key).Scan(&id)
	return id, err
}

func (d *DB) Reminders(ctx context.Context) ([]remind.Reminder, error) {
	rows, _ := d.pool.Query(ctx, "SELECT id, text, plain, at, repeat, last, talk, COALESCE(key, '') FROM reminders") // CollectRows returns the error
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r remind.Reminder, err error) {
		var at, last *time.Time
		err = row.Scan(&r.ID, &r.Text, &r.Plain, &at, &r.Repeat, &last, &r.Talk, &r.Key)
		if at != nil {
			r.At = *at
		}
		if last != nil {
			r.Last = *last
		}
		return r, err
	})
}

func (d *DB) ChangeReminder(ctx context.Context, r remind.Reminder) error {
	return d.one(ctx, "UPDATE reminders SET at = $1, repeat = $2, last = $3, talk = $4 WHERE id = $5",
		null(r.At), string(r.Repeat), null(r.Last), r.Talk, r.ID)
}

func (d *DB) DeleteReminder(ctx context.Context, id int64) error {
	return d.one(ctx, "DELETE FROM reminders WHERE id = $1", id)
}

func (d *DB) Talk(ctx context.Context, id string) (state []byte, err error) {
	err = d.pool.QueryRow(ctx, "SELECT state FROM talks WHERE id = $1", id).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return state, err
}

func (d *DB) SaveTalk(ctx context.Context, id string, was, state []byte) error {
	q, args := "UPDATE talks SET state = $2, at = now() WHERE id = $1 AND state = $3", []any{id, state, was}
	switch {
	case was == nil && state == nil:
		return nil
	case was == nil:
		q, args = "INSERT INTO talks VALUES ($1, $2, now()) ON CONFLICT DO NOTHING", args[:2]
	case state == nil:
		q, args = "DELETE FROM talks WHERE id = $1 AND state = $2", []any{id, was}
	}
	err := d.one(ctx, q, args...)
	if errors.Is(err, core.ErrNotFound) {
		return core.ErrChanged
	}
	return err
}

func (d *DB) Talks(ctx context.Context) ([]string, error) {
	rows, _ := d.pool.Query(ctx, "SELECT id FROM talks ORDER BY at DESC") // CollectRows returns the error
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (d *DB) one(ctx context.Context, q string, args ...any) error {
	tag, err := d.pool.Exec(ctx, q, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return core.ErrNotFound
	}
	return err
}
