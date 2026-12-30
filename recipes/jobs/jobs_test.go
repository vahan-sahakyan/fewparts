package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTest(t *testing.T) *sql.DB {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "jobs.db")+
		"?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestEveryJobRunsOnce(t *testing.T) {
	db := openTest(t)
	const n = 2000
	for i := range n {
		if err := Add(t.Context(), db, fmt.Sprint(i), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	runs := map[string]int{}
	var wg sync.WaitGroup
	start := time.Now()
	for range 4 {
		wg.Go(func() {
			for {
				found, err := Next(t.Context(), db, time.Minute, func(_ context.Context, body string) error {
					mu.Lock()
					defer mu.Unlock()
					runs[body]++
					return nil
				})
				if err != nil {
					t.Error(err)
				}
				if !found || err != nil {
					return
				}
			}
		})
	}
	wg.Wait()
	t.Logf("4 workers: %.0f jobs a second", n/time.Since(start).Seconds())
	if len(runs) != n {
		t.Fatalf("%d of %d jobs ran", len(runs), n)
	}
	for body, times := range runs {
		if times != 1 {
			t.Errorf("job %s ran %d times", body, times)
		}
	}
}

func TestFailedJobComesBackThenStops(t *testing.T) {
	db := openTest(t)
	if err := Add(t.Context(), db, "x", time.Now()); err != nil {
		t.Fatal(err)
	}
	fail := func(context.Context, string) error { return errors.New("no luck") }
	for try := range maxTries {
		if found, err := Next(t.Context(), db, time.Minute, fail); !found || err == nil {
			t.Fatalf("try %d: got %v, %v", try, found, err)
		}
		if found, _ := Next(t.Context(), db, time.Minute, fail); found {
			t.Fatal("the job came back before its lease was over")
		}
		db.Exec("UPDATE jobs SET run_at = 0") // the lease is over
	}
	if found, _ := Next(t.Context(), db, time.Minute, fail); found {
		t.Fatal("the job ran more than maxTries times")
	}
}
