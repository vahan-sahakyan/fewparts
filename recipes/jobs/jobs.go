// Package jobs is a work queue in one SQLite table.
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const Schema = `CREATE TABLE IF NOT EXISTS jobs (
	id     INTEGER PRIMARY KEY AUTOINCREMENT,
	body   TEXT    NOT NULL,
	run_at INTEGER NOT NULL, -- Unix seconds; a claimed job has this moved into the future
	tries  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS jobs_due ON jobs (run_at);`

const maxTries = 5 // after that the job stays in the table for you to look at

// Add puts a job in the queue. Pass a *sql.Tx to add it together with your own data, or not at all.
func Add(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, body string, at time.Time) error {
	_, err := db.ExecContext(ctx, "INSERT INTO jobs (body, run_at) VALUES (?, ?)", body, at.Unix())
	return err
}

// Next claims one due job and runs do. It returns false if nothing is due.
// If do fails, or the program dies halfway, the job comes back after the lease.
// So a job can run twice, and do has to be safe to repeat.
func Next(ctx context.Context, db *sql.DB, lease time.Duration, do func(context.Context, string) error) (bool, error) {
	var id int64
	var body string
	now := time.Now()
	err := db.QueryRowContext(ctx, `UPDATE jobs SET run_at = ?, tries = tries + 1
		WHERE id = (SELECT id FROM jobs WHERE run_at <= ? AND tries < ? ORDER BY run_at, id LIMIT 1)
		RETURNING id, body`, now.Add(lease).Unix(), now.Unix(), maxTries).Scan(&id, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, lease) // stop before someone else may claim it
	defer cancel()
	if err := do(ctx, body); err != nil {
		return true, err
	}
	_, err = db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM jobs WHERE id = ?", id)
	return true, err
}
