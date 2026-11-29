package testdb

import (
	"context"
	"testing"
	"time"
)

func TestWaitForLockWaiterSeesABlockedStatement(t *testing.T) {
	d := Open(t)
	ctx := context.Background()
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // test cleanup
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(424242)`); err != nil {
		t.Fatal(err)
	}
	if err := waitForLockWaiter(ctx, admin, "lockwait_marker", 100*time.Millisecond); err == nil {
		t.Fatal("reported a waiter while nothing waited")
	}
	done := make(chan error, 1)
	go func() {
		_, err := d.Pool().Exec(ctx, `SELECT pg_advisory_xact_lock(424242) /* lockwait_marker */`)
		done <- err
	}()
	if err := waitForLockWaiter(ctx, admin, "lockwait_marker", 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
