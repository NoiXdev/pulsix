package testdb

import (
	"context"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
)

// QueryFailer is a pgx.QueryTracer for OpenTraced that makes one sqlc
// query fail: once armed with Fail, the nth execution of the named query
// starts with an already-ended context, so pgx returns context.Canceled
// before anything reaches the server. The statements before it run for
// real, and the transaction around it is still open, so a store's error
// path for a step in the middle of a transaction runs as it would for a
// database failure there. Queries are matched by the "-- name: <Name> "
// line sqlc puts at the top of each one.
type QueryFailer struct {
	mu   sync.Mutex
	name string
	nth  int
	seen int
}

// Fail arms the failer: the nth (1-based) execution of the query name
// from now on fails; the failer disarms itself after that one.
func (f *QueryFailer) Fail(name string, nth int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name, f.nth, f.seen = name, nth, 0
}

// Reset disarms the failer.
func (f *QueryFailer) Reset() { f.Fail("", 0) }

// TraceQueryStart implements pgx.QueryTracer.
func (f *QueryFailer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.name == "" || !strings.HasPrefix(data.SQL, "-- name: "+f.name+" ") {
		return ctx
	}
	f.seen++
	if f.seen != f.nth {
		return ctx
	}
	f.name = ""
	ended, cancel := context.WithCancel(ctx)
	cancel()
	return ended
}

// TraceQueryEnd implements pgx.QueryTracer.
func (f *QueryFailer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
