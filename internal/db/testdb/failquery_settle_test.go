package testdb

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// TestSweepWaitsForTheServerToEndAClosedSession: a session whose client
// closed its connection lives on until the server reads the close, here
// held off by a lock wait; Sweep's wait (awaitClosedSession) returns only
// once the server has ended it, so a check never meets its locks.
func TestSweepWaitsForTheServerToEndAClosedSession(t *testing.T) {
	f := &QueryFailer{}
	d := OpenTraced(t, f)
	ctx := context.Background()

	holder, err := d.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_lock(4243)`); err != nil {
		t.Fatal(err)
	}

	pooled, err := d.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	victim := pooled.Hijack()
	pid := victim.PgConn().PID()
	// The victim's transaction takes a lock, then waits for the holder's;
	// a waiting backend does not read its socket.
	if _, err := victim.Exec(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	if _, err := victim.Exec(ctx, `SELECT pg_advisory_xact_lock(4244)`); err != nil {
		t.Fatal(err)
	}
	// The query goes out on the socket behind pgx's back, so pgx never
	// waits for its answer (nor cancels it when the socket closes).
	msg, err := (&pgproto3.Query{String: `SELECT pg_advisory_lock(4243)`}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := victim.PgConn().Conn().Write(msg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		var n int
		_ = admin.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock'`, pid).Scan(&n)
		return n == 1
	})
	// The client side goes away, as pgx closes the connection of a failed
	// COMMIT; the server's session stays, waiting.
	_ = victim.PgConn().Conn().Close()
	_ = victim.Close(ctx)
	if !victim.IsClosed() {
		t.Fatal("the victim connection is not closed")
	}

	f.mu.Lock()
	f.conn, f.pid = victim, pid
	f.mu.Unlock()
	const hold = 300 * time.Millisecond
	release := time.AfterFunc(hold, func() {
		_, _ = holder.Exec(ctx, `SELECT pg_advisory_unlock(4243)`)
	})
	defer release.Stop()
	start := time.Now()
	f.awaitClosedSession(t)
	if took := time.Since(start); took < hold {
		t.Fatalf("returned after %v, before the server could end the session (%v)", took, hold)
	}
	var free bool
	if err := d.Pool().QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(4244)`).Scan(&free); err != nil || !free {
		t.Fatalf("the ended session's lock is still held: %v, %v", free, err)
	}
}

// waitFor polls cond for up to ten seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in ten seconds")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
