package runrequests_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// sweepScript is memStore with the sweep's list scripted per call: a
// panic, an error, or the real list; EndWait can fail too.
type sweepScript struct {
	*memStore
	mu     sync.Mutex
	calls  int
	steps  []string // "panic", "error" or "" per call
	endErr error
}

func (s *sweepScript) ListDueWaiting(ctx context.Context, staleBefore time.Time) ([]runrequests.Waiting, error) {
	s.mu.Lock()
	i := s.calls
	s.calls++
	s.mu.Unlock()
	if i < len(s.steps) {
		switch s.steps[i] {
		case "panic":
			panic("due list exploded")
		case "error":
			return nil, errors.New("due list unreadable")
		}
	}
	return s.memStore.ListDueWaiting(ctx, staleBefore)
}

func (s *sweepScript) EndWait(ctx context.Context, orgID, id uuid.UUID, to runrequests.Status, expiresAt time.Time, syncError string) (bool, error) {
	if s.endErr != nil {
		return false, s.endErr
	}
	return s.memStore.EndWait(ctx, orgID, id, to, expiresAt, syncError)
}

func (s *sweepScript) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func newSweepService(store runrequests.Store, now time.Time) *runrequests.Service {
	return runrequests.NewService(store, &fakePictures{}, &fakeEnqueuer{}, &fakeValidator{}, &fakeSyncer{}, &fakeAutomation{},
		func() time.Time { return now }, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
}

// TestRunSweeperSurvivesAPanicAndAFailure: the sweeper sweeps at once, then
// on every tick; a panicking or failing sweep is logged and the next one
// still runs, until the context ends.
func TestRunSweeperSurvivesAPanicAndAFailure(t *testing.T) {
	st := &sweepScript{memStore: newMemStore(), steps: []string{"panic", "error"}}
	svc := newSweepService(st, time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		svc.RunSweeper(ctx, time.Millisecond)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for st.count() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("the sweeper swept fewer than three times in 10s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunSweeper did not return after cancel")
	}
}

// TestRunSweeperOnAnEndedContextSweepsOnce: a sweeper started during
// shutdown sweeps once and returns.
func TestRunSweeperOnAnEndedContextSweepsOnce(t *testing.T) {
	st := &sweepScript{memStore: newMemStore()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	newSweepService(st, time.Now()).RunSweeper(ctx, time.Hour)
	if st.count() != 1 {
		t.Fatalf("sweeps = %d, want 1", st.count())
	}
}

func TestSweepReportsItsFailures(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		st := &sweepScript{memStore: newMemStore(), steps: []string{"error"}}
		if err := newSweepService(st, time.Now()).Sweep(context.Background()); err == nil {
			t.Fatal("Sweep() error = nil, want the list failure")
		}
	})
	t.Run("end wait", func(t *testing.T) {
		w := newWiring()
		job := w.startSync(jobs.StatusQueued)
		r := w.syncFirst(t, nil)
		w.store.syncs[job] = memSync{status: jobs.StatusSucceeded}
		st := &sweepScript{memStore: w.store, endErr: errors.New("row locked")}
		if err := newSweepService(st, w.now).Sweep(context.Background()); err == nil || err.Error() != "row locked" {
			t.Fatalf("Sweep() error = %v, want the EndWait failure", err)
		}
		if got := w.get(t, r.ID); got.Status != runrequests.StatusWaitingForSync {
			t.Fatalf("status = %s, want still waiting", got.Status)
		}
	})
}

// A stored expiry outside today's bounds (an older manager's) falls back
// to the default TTL when the sync succeeds, instead of failing the wait.
func TestSweepFallsBackToTheDefaultTTL(t *testing.T) {
	w := newWiring()
	job := w.startSync(jobs.StatusQueued)
	r := w.syncFirst(t, nil)
	stored := w.store.rows[r.ID]
	stored.ExpiresInMinutes = runrequests.MaxExpiresInMinutes + 1
	w.store.rows[r.ID] = stored
	w.store.syncs[job] = memSync{status: jobs.StatusSucceeded}
	if err := w.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.get(t, r.ID); got.Status != runrequests.StatusPending || !got.ExpiresAt.Equal(w.now.Add(runrequests.TTL)) {
		t.Fatalf("request = %s expiring %v, want pending expiring after TTL (%v)", got.Status, got.ExpiresAt, w.now.Add(runrequests.TTL))
	}
}
