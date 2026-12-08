package testdb

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// QueryFailer is a pgx.QueryTracer for OpenTraced that makes one sqlc
// query fail: once armed with Fail, the nth execution of the named query
// starts with an already-ended context, so pgx returns context.Canceled
// before anything reaches the server. The statements before it run for
// real, and the transaction around it is still open, so a store's error
// path for a step in the middle of a transaction runs as it would for a
// database failure there. Queries are matched by the "-- name: <Name> "
// line sqlc puts at the top of each one. FailAny arms it for the nth
// statement the query and batch tracers see instead, for a sweep over every
// step of an operation (Sweep).
//
// Two limits. A failed BEGIN is not a statement inside a transaction: pgx
// closes the connection whose begin failed, and the pool destroys it, so
// the caller sees a failed begin and nothing is left open. And a COPY
// (CopyFrom) or an explicit Prepare goes through tracers this type does
// not implement: it is neither counted nor failed.
type QueryFailer struct {
	mu    sync.Mutex
	name  string
	any   bool
	nth   int
	seen  int
	fired bool
	sql   string
	// conn is the connection the failed statement was to run on.
	conn *pgx.Conn
	pid  uint32
}

// Fail arms the failer: the nth (1-based) execution of the query name
// from now on fails; the failer disarms itself after that one.
func (f *QueryFailer) Fail(name string, nth int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name, f.any, f.nth, f.seen, f.fired, f.conn, f.pid = name, false, nth, 0, false, nil, 0
}

// FailAny arms the failer for the nth (1-based) statement from now on,
// sqlc query or not, BEGIN and SAVEPOINT included, COPY and Prepare not
// (see the type); a batch counts each statement it holds. The failer
// disarms itself after that one.
func (f *QueryFailer) FailAny(nth int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name, f.any, f.nth, f.seen, f.fired, f.conn, f.pid = "", true, nth, 0, false, nil, 0
}

// FailedSQL is the statement the failure armed last failed, "" before it
// happens: a sweep's report names the step with it.
func (f *QueryFailer) FailedSQL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.fired {
		return ""
	}
	return f.sql
}

// Fired reports whether the failure armed last has happened.
func (f *QueryFailer) Fired() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fired
}

// Reset disarms the failer.
func (f *QueryFailer) Reset() { f.Fail("", 0) }

// TraceQueryStart implements pgx.QueryTracer.
func (f *QueryFailer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return f.start(ctx, conn, data.SQL)
}

// TraceQueryEnd implements pgx.QueryTracer.
func (f *QueryFailer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TraceBatchStart implements pgx.BatchTracer: an org-scoped statement
// outside a transaction travels in a batch with its BEGIN, set_config and
// COMMIT (db.DB.Exec), and the whole batch fails when it holds the query.
func (f *QueryFailer) TraceBatchStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	if data.Batch == nil {
		return ctx
	}
	for _, q := range data.Batch.QueuedQueries {
		if ended := f.start(ctx, conn, q.SQL); ended != ctx {
			return ended
		}
	}
	return ctx
}

// TraceBatchQuery implements pgx.BatchTracer.
func (f *QueryFailer) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

// TraceBatchEnd implements pgx.BatchTracer.
func (f *QueryFailer) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// start counts one execution of sql and answers an ended context when it
// is the armed one.
func (f *QueryFailer) start(ctx context.Context, conn *pgx.Conn, sql string) context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.any && (f.name == "" || !strings.HasPrefix(sql, "-- name: "+f.name+" ")) {
		return ctx
	}
	f.seen++
	if f.seen != f.nth {
		return ctx
	}
	f.name, f.any, f.fired, f.sql = "", false, true, sql
	f.conn, f.pid = conn, 0
	if conn != nil {
		f.pid = conn.PgConn().PID()
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	return ended
}

// Sweep runs one operation once per statement it executes, failing the
// first statement on the first run, the second on the second, and so on,
// until a run finishes without reaching the armed statement. setup runs
// before each run, unarmed, and returns the operation for that run (fresh
// fixtures for an operation that commits part of its work before a later
// step fails). check sees each failed run's step and error; Sweep returns
// how many statements the clean run executed, which a caller pins so a
// sweep that stops early is noticed. A run whose failure the operation
// swallows (a best-effort step) passes check an error of nil.
func (f *QueryFailer) Sweep(t testing.TB, setup func() func() error, check func(step int, err error)) int {
	t.Helper()
	for step := 1; ; step++ {
		op := setup()
		f.FailAny(step)
		err := op()
		if !f.Fired() {
			f.Reset()
			if err != nil {
				t.Fatalf("sweep: the clean run after %d failed steps = %v", step-1, err)
			}
			return step - 1
		}
		f.awaitClosedSession(t)
		check(step, err)
		if step > 500 {
			t.Fatalf("sweep: still failing after %d steps", step)
		}
	}
}

// awaitClosedSession returns once the server has ended the session of the
// connection the last failure was to run on, when the operation closed that
// connection. pgx closes the connection of a transaction whose COMMIT failed
// (the statement never reached the server), and the server ends the session,
// rolling the transaction back and releasing its locks, only when it reads
// the close: on a loaded machine after the operation has returned. A check
// that ran before then would meet the failed step's locks (an organization's
// advisory lock made the next personal notification pass skip the
// organization, flaky TestNotificationsSurviveADatabaseFailureAtEveryStep).
func (f *QueryFailer) awaitClosedSession(t testing.TB) {
	t.Helper()
	f.mu.Lock()
	conn, pid := f.conn, f.pid
	f.mu.Unlock()
	if conn == nil || pid == 0 || !conn.IsClosed() {
		return
	}
	ctx := context.Background()
	probe, err := pgx.ConnectConfig(ctx, conn.Config())
	if err != nil {
		t.Fatalf("sweep: connect to wait for session %d: %v", pid, err)
	}
	defer func() { _ = probe.Close(ctx) }()
	deadline := time.Now().Add(time.Minute)
	for {
		var alive bool
		if err := probe.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)`, pid).Scan(&alive); err != nil {
			t.Fatalf("sweep: look for session %d: %v", pid, err)
		}
		if !alive {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sweep: the server has not ended session %d a minute after its connection closed", pid)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// SweepEach sweeps every operation of ops (Sweep, the same operation on
// each run) in name order, each in a subtest of its name, and fails the test for a failed step whose error
// does not carry the injected context.Canceled: a store reports the
// failure of each statement it runs, wrapped with %w. It returns the
// statements each operation's clean run executed, by name.
func (f *QueryFailer) SweepEach(t *testing.T, ops map[string]func() error) map[string]int {
	t.Helper()
	names := make([]string, 0, len(ops))
	for name := range ops {
		names = append(names, name)
	}
	sort.Strings(names)
	steps := make(map[string]int, len(ops))
	for _, name := range names {
		op := ops[name]
		t.Run(name, func(t *testing.T) {
			steps[name] = f.Sweep(t, func() func() error { return op }, func(step int, err error) {
				if !errors.Is(err, context.Canceled) {
					t.Errorf("step %d failed: error %v does not carry the failure", step, err)
				}
			})
		})
	}
	return steps
}
