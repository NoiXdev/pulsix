package testdb

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db"
)

// lockWaitQuery counts the other backends of the test database that are
// waiting on a lock while running a statement that contains $1. It runs on
// the superuser pool: pulsix_app may not read another session's statement
// or wait event.
const lockWaitQuery = `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid()
  AND wait_event_type = 'Lock' AND query LIKE '%' || $1 || '%'`

// WaitForLockWaiter polls pg_stat_activity until another backend of the
// test database waits on a lock while running a statement that contains
// statement (e.g. "git_repos"), and fails t if none does within timeout.
// A race test calls it before committing the transaction that holds the
// lock, so the test proves the contender really waited instead of passing
// because the contender had not started yet.
func WaitForLockWaiter(t testing.TB, statement string, timeout time.Duration) {
	t.Helper()
	once.Do(start)
	fatalOnErr(t, errC)
	fatalOnErr(t, waitForLockWaiter(context.Background(), admin, statement, timeout))
}

func waitForLockWaiter(ctx context.Context, d *db.DB, statement string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var n int
		if err := d.Pool().QueryRow(ctx, lockWaitQuery, statement).Scan(&n); err != nil {
			return fmt.Errorf("read pg_stat_activity: %w", err)
		}
		if n > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no backend waited on a lock running %q within %s", statement, timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
