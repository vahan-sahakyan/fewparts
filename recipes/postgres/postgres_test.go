package postgres

import (
	"os"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/remind/remindtest"
)

// DATABASE_URL must point at an empty database.
func TestContract(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL is not set")
	}
	db, err := Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer db.pool.Exec(t.Context(), "DROP TABLE items, reminders, talks")
	coretest.Memory(t, db)
	remindtest.Store(t, db)
	coretest.Talks(t, db)
}
