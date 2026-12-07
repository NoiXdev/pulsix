package notify_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notify"
)

// TestDigestSurvivesADatabaseFailureAtEveryStep fails each statement of a
// digest's life in turn (testdb.QueryFailer.Sweep): store its settings,
// read them back, store a schedule's rules, and send the digest at its
// tick. Each run is a fresh organization. A failed statement fails its
// call with the cause, or is one the tick logs and leaves the digest due
// for; the period is never recorded as sent without its message.
func TestDigestSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	now := time.Date(2026, 9, 22, 8, 0, 0, 0, time.UTC)
	due := time.Date(2026, 9, 28, 8, 0, 30, 0, time.UTC)
	week := notify.DigestSummary{Schedules: []notify.DigestSchedule{{Name: "Nightly", Runs: 2}}}
	n := 0
	var w *outboxWorld
	steps := failer.Sweep(t, func() func() error {
		n++
		w = newOutboxWorldOn(t, d, "digest-sweep-"+strconv.Itoa(n))
		return func() error {
			scoped := db.WithOrgScope(ctx, w.org)
			store := notify.NewSQLStore(w.d)
			svc := notify.NewService(notify.Deps{Channels: store, Digests: store, Rules: store, Now: func() time.Time { return now }})
			if _, err := svc.SetDigest(scoped, w.org, notify.DigestInput{Enabled: true, Weekday: "mon", Time: "08:00", Timezone: "UTC", Channels: []uuid.UUID{w.chA.ID, w.chB.ID}}); err != nil {
				return err
			}
			if _, err := svc.Digest(scoped, w.org); err != nil {
				return err
			}
			if _, err := svc.SetScheduleRules(scoped, w.org, w.schedule, []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID}}}); err != nil {
				return err
			}
			if _, err := svc.ScheduleRules(scoped, w.org, w.schedule); err != nil {
				return err
			}
			ticker := notify.NewDigestTicker(notify.NewDigestSQLStore(w.d, quiet(), nil), fixedBuilder{sum: week}, w.outbox, time.Minute, func() time.Time { return due }, nil, quiet())
			_, err := ticker.Tick(ctx)
			return err
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		var period *string
		if err := w.d.Pool().QueryRow(ctx, `SELECT last_period FROM notification_digests WHERE org_id = $1`, w.org).Scan(&period); err == nil && period != nil && *period != "" {
			if got := len(w.queued(t)); got == 0 {
				t.Errorf("step %d failed (%.80s): the period is recorded as sent with no message queued", step, failer.FailedSQL())
			}
		}
	})
	if steps < 15 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
	if got := w.queued(t); len(got) != 2 {
		t.Fatalf("the clean run queued %d digests, want one per channel", len(got))
	}
}
