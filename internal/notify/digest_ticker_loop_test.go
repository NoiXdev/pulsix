package notify_test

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

	"github.com/noixdev/pulsix/internal/notify"
)

// scriptedDigestQueue answers each ProcessDue with the next scripted
// outcome: an error, a panic, or a clean empty batch.
type scriptedDigestQueue struct {
	mu    sync.Mutex
	calls int
	steps []func() (int, error)
}

func (q *scriptedDigestQueue) ProcessDue(context.Context, time.Time, int, func(context.Context, pgx.Tx, notify.DueDigest) error) (int, error) {
	q.mu.Lock()
	i := q.calls
	q.calls++
	q.mu.Unlock()
	if i < len(q.steps) {
		return q.steps[i]()
	}
	return 0, nil
}

func (q *scriptedDigestQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.calls
}

// TestDigestTickerRunSurvivesFailuresAndPanics: a failing tick is logged, a
// panicking one is recovered and logged, and the loop keeps ticking until
// its sleep reports the context gone.
func TestDigestTickerRunSurvivesFailuresAndPanics(t *testing.T) {
	q := &scriptedDigestQueue{steps: []func() (int, error){
		func() (int, error) { return 0, errors.New("lock due digests: db down") },
		func() (int, error) { panic("queue exploded") },
	}}
	var logged bytes.Buffer
	sleeps := 0
	sleep := func(context.Context, time.Duration) error {
		sleeps++
		if sleeps == 3 {
			return context.Canceled
		}
		return nil
	}
	tk := notify.NewDigestTicker(q, fakeBuilder{}, &recordingDigestOutbox{}, time.Minute, nil, sleep, slog.New(slog.NewTextHandler(&logged, nil)))
	tk.Run(context.Background())

	if q.count() != 3 {
		t.Fatalf("ticks = %d, want 3 (one per sleep until it reported the context gone)", q.count())
	}
	for _, want := range []string{"digest tick failed", "db down", "digest tick panicked", "queue exploded"} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("log = %q, want it to contain %q", logged.String(), want)
		}
	}
}

// TestDigestTickerStaysQuietOnShutdown: a tick that fails because the
// manager is shutting down is not an error worth logging.
func TestDigestTickerStaysQuietOnShutdown(t *testing.T) {
	q := &scriptedDigestQueue{steps: []func() (int, error){
		func() (int, error) { return 0, context.Canceled },
	}}
	var logged bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	notify.NewDigestTicker(q, fakeBuilder{}, &recordingDigestOutbox{}, time.Minute, nil, nil, slog.New(slog.NewTextHandler(&logged, nil))).Run(ctx)
	if q.count() != 1 || logged.Len() != 0 {
		t.Fatalf("ticks = %d, log = %q; want one tick and nothing logged", q.count(), logged.String())
	}
}

// TestDigestTickerDefaultSleepWaitsForTheTick drives Run with the default
// sleep and a short tick: it ticks again after each tick period and
// returns once cancelled.
func TestDigestTickerDefaultSleepWaitsForTheTick(t *testing.T) {
	q := &scriptedDigestQueue{}
	tk := notify.NewDigestTicker(q, fakeBuilder{}, &recordingDigestOutbox{}, time.Millisecond, nil, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		tk.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for q.count() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("Run ticked fewer than twice in 10s")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// TestDigestTickRefusesAnUnknownTimezone: a due digest whose stored zone
// does not resolve is not built (the store keeps it due and disables it).
func TestDigestTickRefusesAnUnknownTimezone(t *testing.T) {
	now := time.Date(2026, 9, 28, 6, 0, 30, 0, time.UTC)
	org := uuid.Must(uuid.NewV7())
	q := &fakeDigestQueue{due: []notify.DueDigest{{OrgID: org, Occurrence: now, Timezone: "Mars/Olympus_Mons"}}}
	outbox := &recordingDigestOutbox{sums: map[uuid.UUID]notify.DigestSummary{}}
	tk := notify.NewDigestTicker(q, fakeBuilder{}, outbox, time.Minute, func() time.Time { return now }, nil, quiet())
	if _, err := tk.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := q.handled[org]; !errors.Is(err, notify.ErrInvalidInput) || !strings.Contains(err.Error(), "Mars/Olympus_Mons") {
		t.Fatalf("handle error = %v, want ErrInvalidInput naming the zone", err)
	}
	if len(outbox.sums) != 0 {
		t.Fatalf("enqueued = %+v, want nothing", outbox.sums)
	}
}
