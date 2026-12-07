package requestnotify_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/requestnotify"
)

// TestNotifierSurvivesADatabaseFailureAtEveryStep fails each statement of
// a run request's notifications in turn (testdb.QueryFailer.Sweep): the
// setting is stored, a pending request is announced by a tick, sent,
// rejected,
// followed up at once and by the next tick. Each run is a fresh
// organization. A failed statement fails its call with the cause, or is
// one the notifier logs and leaves for the next tick, which then
// announces and follows up what the failed one did not.
func TestNotifierSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n := 0
	var w *sqlWorld
	var id uuid.UUID
	steps := failer.Sweep(t, func() func() error {
		n++
		w = newSQLWorldOn(t, d, "rrn-sweep-"+strconv.Itoa(n))
		id = w.request(t, time.Hour)
		return func() error {
			if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}, RotationID: &w.rotation}); err != nil {
				return err
			}
			if _, err := w.settings.Get(w.ctx, w.org); err != nil {
				return err
			}
			if err := w.notifier.Tick(bg); err != nil {
				return err
			}
			// The dispatcher sent the announcement.
			if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
				return err
			}
			if _, err := w.svc.Reject(w.ctx, w.org, id, w.user); err != nil {
				return err
			}
			w.notifier.Decided(w.ctx, w.org, id)
			return w.notifier.Tick(bg)
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 20 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
	closed := 0
	for _, dl := range w.deliveries(t) {
		if dl.key == "run-request:"+id.String()+":closed" {
			closed++
		}
	}
	if closed != 2 {
		t.Fatalf("the clean run sent %d follow-ups, want one per told channel", closed)
	}
}
