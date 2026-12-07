package triggers_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestSettleSurvivesADatabaseFailureAtEveryStep fails each statement of a
// settling trigger's life in turn (testdb.QueryFailer.Sweep): create it,
// collect two deliveries, start the collected run at its tick, collect
// again and run it now, collect once more and discard it. Each run is a
// fresh organization. A failed statement fails its call with the cause,
// or is one the tick logs and leaves for the next tick; either way no
// failure starts a run twice under different idempotency keys.
func TestSettleSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n := 0
	var w *settleWorld
	steps := failer.Sweep(t, func() func() error {
		n++
		w = newSettleWorldOn(t, d, "settle-sweep-"+strconv.Itoa(n))
		w.runs.now = w.clock.Now
		return func() error {
			c, err := w.svc.Create(w.scoped, w.org, uuid.Must(uuid.NewV7()), w.input(10, nil))
			if err != nil {
				return err
			}
			for _, ref := range []string{"v1", "v2"} {
				if _, err := send(ctx, w.svc, c, ref); err != nil {
					return err
				}
				w.clock.Add(3 * time.Second)
			}
			w.clock.Add(20 * time.Second)
			for range 2 {
				if _, err := w.ticker.Tick(ctx); err != nil {
					return err
				}
			}
			if _, err := send(ctx, w.svc, c, "v3"); err != nil {
				return err
			}
			if _, err := w.svc.RunPending(w.scoped, w.org, c.Trigger.ID, uuid.Must(uuid.NewV7())); err != nil {
				return err
			}
			if _, err := send(ctx, w.svc, c, "v4"); err != nil {
				return err
			}
			if err := w.svc.DiscardPending(w.scoped, w.org, c.Trigger.ID); err != nil {
				return err
			}
			_, err = w.svc.Deliveries(w.scoped, w.org, c.Trigger.ID, 100)
			return err
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		// A start whose write-back failed is asked again with the same
		// idempotency key, which the jobs service answers with the run
		// it already started (TestSettleCrashReplayStartsNoSecondRun).
		if n := distinctRuns(w); n > 2 {
			t.Errorf("step %d failed (%.80s): %d distinct runs started, want at most 2", step, failer.FailedSQL(), n)
		}
	})
	if steps < 20 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
	if runs := w.started(); len(runs) != 2 {
		t.Fatalf("the clean run started %d runs, want 2", len(runs))
	}
}

// distinctRuns is how many distinct idempotency keys w's runs carry.
func distinctRuns(w *settleWorld) int {
	keys := map[string]bool{}
	for _, r := range w.started() {
		keys[r.IdempotencyKey] = true
	}
	return len(keys)
}
