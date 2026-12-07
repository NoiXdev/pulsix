package personalnotify

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestNotificationsSurviveADatabaseFailureAtEveryStep fails each statement
// of a person's notifications in turn (testdb.QueryFailer.Sweep): a
// critical alert is announced in the app, by mail and by push, the inbox
// is read, counted and marked read, the mail and push logs are read, and
// the closed alert's announcements are forgotten at the next tick. Each
// run is a fresh organization. A failed statement fails its call with the
// cause, and the next tick announces what the failed one did not, once.
func TestNotificationsSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	f := fixture{t, testdb.OpenTraced(t, failer)}
	n := 0
	var w *world
	steps := failer.Sweep(t, func() func() error {
		n++
		slug := "pn-sweep-" + strconv.Itoa(n)
		w = worldOn(f, slug)
		w.notifier.SetMail(&mailReady{ok: true})
		w.notifier.SetPush(true)
		w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindEmail, notifyprefs.ValueOn)
		w.browser(w.viewer)
		a := w.alert("crit")
		w.event(a, "opened")
		w.event(a, "severity_raised")
		return func() error {
			if err := w.notifier.Pass(bg, w.org); err != nil {
				return err
			}
			page, err := w.inbox.List(bg, w.viewer, slug, 0)
			if err != nil {
				return err
			}
			if _, err := w.inbox.Unread(bg, w.viewer, slug); err != nil {
				return err
			}
			if len(page.Items) > 0 {
				if err := w.inbox.MarkRead(bg, w.viewer, page.Items[0].ID); err != nil {
					return err
				}
			}
			if err := w.inbox.MarkAllRead(bg, w.viewer, slug); err != nil {
				return err
			}
			if _, err := NewMailLog(NewSQLStore(w.d)).Recent(bg, w.viewer); err != nil {
				return err
			}
			if _, err := NewPushLog(NewSQLStore(w.d)).Recent(bg, w.viewer); err != nil {
				return err
			}
			if _, err := w.d.Pool().Exec(bg, `UPDATE alerts SET closed_at = now(), closed_reason = 'resolved' WHERE id = $1`, a); err != nil {
				return err
			}
			if _, err := w.d.Pool().Exec(bg, `INSERT INTO alert_events (org_id, alert_id, at, kind) VALUES ($1, $2, now(), 'closed')`, w.org, a); err != nil {
				return err
			}
			return w.notifier.Pass(bg, w.org)
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		if err := w.notifier.Pass(bg, w.org); err != nil {
			t.Fatalf("step %d failed: the next pass = %v", step, err)
		}
		if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
			t.Errorf("step %d failed (%.80s): the alert made %d items after the next pass, want 1", step, failer.FailedSQL(), n)
		}
	})
	if steps < 30 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
