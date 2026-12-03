package chain_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/chain"
)

// loopStore is fakeStarterStore with the sweep and the batch lock failing
// or panicking on demand.
type loopStore struct {
	*fakeStarterStore
	sweepErr  error
	lockDue   error
	panicLock bool
}

func (s *loopStore) SweepStale(ctx context.Context, now time.Time, limit int) (int, error) {
	if s.sweepErr != nil {
		return 0, s.sweepErr
	}
	return s.fakeStarterStore.SweepStale(ctx, now, limit)
}

func (s *loopStore) LockDue(ctx context.Context, now time.Time, limit int) (chain.DueBatch, error) {
	if s.panicLock {
		panic("lock exploded")
	}
	if s.lockDue != nil {
		return nil, s.lockDue
	}
	return s.fakeStarterStore.LockDue(ctx, now, limit)
}

// syncLog is a log destination a test reads while the loop writes; every
// write is announced on written.
type syncLog struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	written chan struct{}
}

func newSyncLog() *syncLog { return &syncLog{written: make(chan struct{}, 64)} }

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case l.written <- struct{}{}:
	default:
	}
	return l.buf.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// loopStarter is the fixture's starter on store, logging into a syncLog.
func loopStarter(f *starterFixture, store chain.StarterStore) (*chain.Starter, *syncLog) {
	logs := newSyncLog()
	names := fakeNames{names: map[uuid.UUID]string{f.tmpl: "listmonk", f.parentTmpl: "cloudpanel"}}
	s := chain.NewStarter(store, f.runs, names, f.maint, f.guards, f.audit, func() time.Time { return f.now },
		slog.New(slog.NewTextHandler(logs, nil)), chain.WithTick(testTick))
	return s, logs
}

// TestStarterRunSurvivesFailingTicks: Run ticks at once and stops with
// the context; a tick that fails or panics is logged and the loop goes on,
// and a failure caused by the shutdown itself is not logged.
func TestStarterRunSurvivesFailingTicks(t *testing.T) {
	boom := errors.New("database gone")
	for _, tc := range []struct {
		name    string
		store   func(base *fakeStarterStore) *loopStore
		ended   bool
		wantLog string
	}{
		{"tick fails", func(b *fakeStarterStore) *loopStore { return &loopStore{fakeStarterStore: b, lockDue: boom} }, false, "follow-up tick failed"},
		{"tick panics", func(b *fakeStarterStore) *loopStore { return &loopStore{fakeStarterStore: b, panicLock: true} }, false, "follow-up tick panicked"},
		{"shutdown", func(b *fakeStarterStore) *loopStore {
			return &loopStore{fakeStarterStore: b, lockDue: context.Canceled}
		}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStarterFixture(t)
			s, logs := loopStarter(f, tc.store(f.store))
			runCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.ended {
				cancel()
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				s.Run(runCtx)
			}()
			if !tc.ended {
				// The first tick runs, and logs, before Run waits for
				// the ticker (testTick, far longer than this test).
				select {
				case <-logs.written:
				case <-time.After(5 * time.Second):
					t.Fatal("the first tick logged nothing")
				}
				cancel()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not stop with its context")
			}
			if tc.wantLog != "" && !strings.Contains(logs.String(), tc.wantLog) {
				t.Fatalf("log %q lacks %q", logs.String(), tc.wantLog)
			}
			if tc.wantLog == "" && strings.Contains(logs.String(), "follow-up tick failed") {
				t.Fatalf("a shutdown was logged as a failure: %q", logs.String())
			}
		})
	}
}

// TestStarterTickEdges: a failing sweep is logged and starting goes on; a
// failing batch lock is the tick's error; a tick whose context ended after
// the lock leaves every row due and still commits.
func TestStarterTickEdges(t *testing.T) {
	boom := errors.New("database gone")

	f := newStarterFixture(t)
	r := f.row()
	s, logs := loopStarter(f, &loopStore{fakeStarterStore: f.store, sweepErr: boom})
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "follow-up sweep failed") || r.State != chain.StateStarted {
		t.Fatalf("after a failing sweep: row %s, log %q; want the row started and the sweep logged", r.State, logs.String())
	}

	f = newStarterFixture(t)
	f.row()
	s, _ = loopStarter(f, &loopStore{fakeStarterStore: f.store, lockDue: boom})
	if err := s.Tick(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("tick with a failing lock = %v, want its error", err)
	}

	f = newStarterFixture(t)
	r = f.row()
	s, logs = loopStarter(f, f.store)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Tick(ended); err != nil {
		t.Fatal(err)
	}
	if r.State != chain.StateDue || len(f.runs.reqs) != 0 || !strings.Contains(logs.String(), "follow-up batch deadline reached") {
		t.Fatalf("after an ended tick: row %s, %d runs, log %q; want the row left due", r.State, len(f.runs.reqs), logs.String())
	}
}

type failingNotifier struct{ err error }

func (n failingNotifier) FollowUpSkipped(context.Context, pgx.Tx, chain.SkipNotice) error {
	return n.err
}

// TestStarterSkipStandsWhenItsNotificationFails: the decision is recorded
// although its notification could not be queued, and the loss is logged.
func TestStarterSkipStandsWhenItsNotificationFails(t *testing.T) {
	f := newStarterFixture(t)
	r := f.row(f.fromSchedule)
	f.guards.mode, f.guards.found = "skip", true
	f.maint.in[f.h2] = true
	s, logs := loopStarter(f, f.store)
	s.SetNotifier(failingNotifier{errors.New("outbox full")})
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.State != chain.StateSkipped {
		t.Fatalf("row = %s, want skipped", r.State)
	}
	if !strings.Contains(logs.String(), "its notification is lost") || !strings.Contains(logs.String(), "outbox full") {
		t.Fatalf("log %q, want the lost notification named", logs.String())
	}
}

// TestNewStarterDefaults: without a clock or a logger the starter runs on
// the wall clock and the default logger.
func TestNewStarterDefaults(t *testing.T) {
	f := newStarterFixture(t)
	f.row(func(r *chain.FollowUp) {
		past := time.Now().Add(-time.Minute)
		r.NextAttemptAt = &past
	})
	names := fakeNames{names: map[uuid.UUID]string{f.tmpl: "listmonk", f.parentTmpl: "cloudpanel"}}
	s := chain.NewStarter(f.store, f.runs, names, f.maint, f.guards, f.audit, nil, nil)
	if err := s.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.runs.reqs) != 1 {
		t.Fatalf("runs = %d, want the row due on the wall clock started", len(f.runs.reqs))
	}
}
