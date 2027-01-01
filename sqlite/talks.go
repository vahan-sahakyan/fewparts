package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// DB is a core.Talks too.
var _ core.Talks = (*DB)(nil)

func (d *DB) Talk(ctx context.Context, id string) (state []byte, err error) {
	err = d.db.QueryRowContext(ctx, "SELECT state FROM talks WHERE id = ?", id).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return state, err
}

func (d *DB) SaveTalk(ctx context.Context, id string, was, state []byte) error {
	q, args := "UPDATE talks SET state = ?, at = ? WHERE id = ? AND state = ?", []any{state, time.Now().UnixNano(), id, was}
	switch {
	case was == nil && state == nil:
		return nil
	case was == nil:
		q, args = "INSERT INTO talks (state, at, id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", args[:3]
	case state == nil:
		q, args = "DELETE FROM talks WHERE id = ? AND state = ?", args[2:]
	}
	err := d.one(ctx, q, args...)
	if errors.Is(err, core.ErrNotFound) {
		return core.ErrChanged
	}
	return err
}

func (d *DB) Talks(ctx context.Context) (ids []string, err error) {
	rows, err := d.db.QueryContext(ctx, "SELECT id FROM talks ORDER BY at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
