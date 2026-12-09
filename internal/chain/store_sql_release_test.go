package chain_test

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
)

// lockedBuffer is a log sink safe for the store's goroutine and the test's.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestSweepNamesAFailedSavepointRelease fails each statement of a stale
// follow-up sweep in turn (testdb.QueryFailer.Sweep). A run group whose
// savepoint cannot be released is left pending and logged, and the log
// line names the release.
func TestSweepNamesAFailedSavepointRelease(t *testing.T) {
	logs := &lockedBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	failer := &testdb.QueryFailer{}
	e := newTracedEnv(t, failer)
	later := time.Now().Add(time.Hour)
	failer.Sweep(t, func() func() error {
		follow := e.template("follow-" + uuid.NewString()[:8])
		root := e.template("root-"+uuid.NewString()[:8], follow)
		group := newID()
		e.plan(group, root, nil)
		e.job(group, "succeeded", nil, nil)
		return func() error { _, err := e.store.SweepStale(ctx, later, 10); return err }
	}, func(int, error) {})
	if !strings.Contains(logs.String(), "release sweep savepoint: ") {
		t.Fatalf("no sweep step was logged as a failed release; log:\n%s", logs.String())
	}
}
