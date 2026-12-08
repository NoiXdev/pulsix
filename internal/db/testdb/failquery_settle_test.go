package testdb

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// TestSweepChecksOnlyOnceTheFailedCommitsSessionEnded sweeps a real
// transaction on the traced pool: it takes a transaction-level advisory
// lock and commits. When the failer fails the COMMIT, pgx closes the
// connection, but here the server cannot read the close for a while: the
// session is busy waiting for a lock a holder keeps, as a starved server
// is slow to end it. Sweep's check must not run before the session ended
// and its lock with it; the holder lets go only after a delay, so a check
// that ran at once finds the lock still taken.
func TestSweepChecksOnlyOnceTheFailedCommitsSessionEnded(t *testing.T) {
	f := &QueryFailer{}
	d := OpenTraced(t, f)
	ctx := context.Background()
	// Keys of this test alone, so no other test's lock can meet them.
	txKey, waitKey := rand.Int64(), rand.Int64()
	waitStmt := fmt.Sprintf("SELECT pg_advisory_lock(%d)", waitKey)

	// The holder is off the traced pool, so the failer neither counts nor
	// fails its statements.
	holder, err := admin.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = holder.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock_all()`)
		holder.Release()
	})

	const hold = 300 * time.Millisecond
	var released atomic.Bool
	run := 0
	steps := f.Sweep(t, func() func() error {
		run++
		blocking := run == 3 // begin, the lock, the commit
		return func() error {
			tx, err := d.Pool().Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, txKey); err != nil {
				return err
			}
			if blocking {
				// The holder takes the wait key, and the session sends a
				// statement that waits for it behind pgx's back: a
				// waiting backend does not read its socket.
				if _, err := holder.Exec(ctx, `SELECT pg_advisory_lock($1)`, waitKey); err != nil {
					t.Fatal(err)
				}
				msg, err := (&pgproto3.Query{String: waitStmt}).Encode(nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Conn().PgConn().Conn().Write(msg); err != nil {
					t.Fatal(err)
				}
				fatalOnErr(t, waitForLockWaiter(ctx, admin, waitStmt, 10*time.Second))
				time.AfterFunc(hold, func() {
					released.Store(true)
					_, _ = holder.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, waitKey)
				})
			}
			return tx.Commit(ctx)
		}
	}, func(step int, _ error) {
		var free bool
		if err := d.Pool().QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, txKey).Scan(&free); err != nil {
			t.Fatal(err)
		}
		if !free {
			t.Errorf("step %d failed (%.20q): the check ran while the failed step's session still held its lock", step, f.FailedSQL())
		}
		if step == 3 && !released.Load() {
			t.Errorf("step 3: the check ran before the server could end the failed COMMIT's session")
		}
	})
	if steps != 3 {
		t.Fatalf("the clean run executed %d statements, want 3 (begin, the lock, the commit)", steps)
	}
}
