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
	"github.com/noixdev/pulsix/internal/runrequests"
)

// TestNotifierSurvivesADatabaseFailureAtEveryStep fails each statement of
// a run request's notifications in turn (testdb.QueryFailer.Sweep): the
// setting is stored, a pending request is announced by a tick, sent,
// rejected,
// followed up at once and by the next tick. Each run is a fresh
// organization. A failed statement fails its call with the cause, or is
// one the notifier logs and leaves for the next tick, which then follows
// up a decided request the failed one had announced.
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
		// The next tick makes good what the failed one left: a request
		// that was announced is followed up once it is decided.
		if err := w.notifier.Tick(bg); err != nil {
			t.Fatalf("step %d failed: the next tick = %v", step, err)
		}
		var announced, closed bool
		if qerr := w.d.Pool().QueryRow(bg, `SELECT notified_waiting_at IS NOT NULL, notified_closed_at IS NOT NULL FROM run_requests WHERE id = $1`, id).Scan(&announced, &closed); qerr != nil {
			t.Fatal(qerr)
		}
		if decided, _ := w.svc.Status(w.ctx, w.org, id); announced && decided != runrequests.StatusPending && !closed {
			t.Errorf("step %d failed (%.80s): the request was announced and decided (%s) but never followed up", step, failer.FailedSQL(), decided)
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
