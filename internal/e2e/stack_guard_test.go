package e2e

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/noixdev/pulsix/internal/app"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// stacks holds, per test, the flag its stack sets once the manager closed
// (closeManagerLast); openBeforeStack checks it. An entry lives as long as
// its test.
var stacks sync.Map // testing.TB → *atomic.Bool

// stackClosed is t's flag, made on first use.
func stackClosed(t testing.TB) *atomic.Bool {
	f, loaded := stacks.LoadOrStore(t, new(atomic.Bool))
	if !loaded {
		t.Cleanup(func() { stacks.Delete(t) })
	}
	return f.(*atomic.Bool)
}

// closeManagerLast registers the manager's Close as a cleanup and marks
// t's stack closed once it returned. Every stack builder registers it right
// after app.Build, before the servers, the worker and the agents, so it
// runs last of the stack: a.Close stops every manager loop and closes its
// pool.
func closeManagerLast(t testing.TB, a *app.App) {
	closed := stackClosed(t)
	t.Cleanup(func() {
		a.Close()
		closed.Store(true)
	})
}

// openBeforeStack opens a database handle for an end-to-end test. Call it
// before the stack is built (wireScenario, wireAgentManager): testdb
// truncates every table when the handle's test ends, and that TRUNCATE
// must run after the manager has closed. The manager's loops run until
// a.Close, whatever the test's own context says, and the worker claims
// until its loop stops; a truncate among them deadlocks with any statement
// that locks two tables against its name order (the worker's claim locks
// workers then jobs, the follow-up starter run_follow_ups then jobs), and
// the test fails on its cleanup (backlog 2.160's e2e deadlock). A handle
// opened after the stack fails the test before its truncate runs, every
// time, instead of racing it.
func openBeforeStack(t *testing.T) *db.DB {
	t.Helper()
	closed := stackClosed(t)
	d := testdb.Open(t)
	t.Cleanup(func() {
		if !closed.Load() {
			t.Error("the test database would be truncated before the manager closed (or no manager ran): open it before the stack is built")
		}
	})
	return d
}
