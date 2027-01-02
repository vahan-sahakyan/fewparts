package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/remind"
)

// DB is a remind.Store too. A time that is not there is NULL.
var _ remind.Store = (*DB)(nil)

func unix(t time.Time) sql.NullInt64 { return sql.NullInt64{Int64: t.Unix(), Valid: !t.IsZero()} }

func (d *DB) AddReminder(ctx context.Context, r remind.Reminder) (id int64, err error) {
	// The update changes nothing. It is there because only a row that was written gets returned.
	err = d.db.QueryRowContext(ctx, `INSERT INTO reminders (text, plain, at, repeat, last, talk, key) VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''))
		ON CONFLICT (key) DO UPDATE SET key = key RETURNING id`, r.Text, r.Plain, unix(r.At), string(r.Repeat), unix(r.Last), r.Talk, r.Key).Scan(&id)
	return id, err
}

func (d *DB) Reminders(ctx context.Context) ([]remind.Reminder, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT id, text, plain, at, repeat, last, talk, COALESCE(key, '') FROM reminders")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []remind.Reminder
	for rows.Next() {
		var r remind.Reminder
		var at, last sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Text, &r.Plain, &at, &r.Repeat, &last, &r.Talk, &r.Key); err != nil {
			return nil, err
		}
		if at.Valid {
			r.At = time.Unix(at.Int64, 0)
		}
		if last.Valid {
			r.Last = time.Unix(last.Int64, 0)
		}
		all = append(all, r)
	}
	return all, rows.Err()
}

func (d *DB) ChangeReminder(ctx context.Context, r remind.Reminder) error {
	return d.one(ctx, "UPDATE reminders SET at = ?, repeat = ?, last = ?, talk = ? WHERE id = ?",
		unix(r.At), string(r.Repeat), unix(r.Last), r.Talk, r.ID)
}

func (d *DB) DeleteReminder(ctx context.Context, id int64) error {
	return d.one(ctx, "DELETE FROM reminders WHERE id = ?", id)
}

// one runs a statement that is for one row, and says if the row is not there.
func (d *DB) one(ctx context.Context, q string, args ...any) error {
	res, err := d.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmp.Or(err, core.ErrNotFound)
	}
	return nil
}
