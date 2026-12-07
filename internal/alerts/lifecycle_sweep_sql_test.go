package alerts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/paging"
)

// TestAlertLifecycleSurvivesADatabaseFailureAtEveryStep fails each
// statement of an alert's life in turn (testdb.QueryFailer.Sweep): a tick
// opens it, it is listed, paged, read, acknowledged and snoozed and both
// undone, and a tick after the disk recovered closes it. Each run is a
// fresh organization. A failed statement fails its call with the cause,
// or is one the tick logs and leaves the host due for; either way no alert
// is left without the event that opened or closed it.
func TestAlertLifecycleSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	svc := alerts.NewService(alerts.NewSQLStore(d), time.Now)
	actor := seedUser(t, d)
	var r *lifecycleRig
	steps := failer.Sweep(t, func() func() error {
		r = newLifecycleRigOn(t, d)
		return func() error {
			if _, err := r.ticker.Tick(context.Background()); err != nil {
				return err
			}
			list, _, err := svc.List(r.scopedCtx, r.org, alerts.Filter{}, "", 10)
			if err != nil {
				return err
			}
			if _, _, err := svc.ListPage(r.scopedCtx, r.org, alerts.Filter{}, paging.Page{Number: 1, Size: 10, Sort: "opened", Desc: true}); err != nil {
				return err
			}
			if len(list) == 0 {
				return nil // the tick logged its failure and postponed the host
			}
			id := list[0].ID
			if _, err := svc.Get(r.scopedCtx, r.org, id); err != nil {
				return err
			}
			if err := svc.Acknowledge(r.scopedCtx, r.org, id, actor, "on it"); err != nil {
				return err
			}
			if err := svc.Unacknowledge(r.scopedCtx, r.org, id, actor); err != nil {
				return err
			}
			until := time.Now().Add(time.Hour)
			if err := svc.Snooze(r.scopedCtx, r.org, id, actor, &until, false); err != nil {
				return err
			}
			if err := svc.Unsnooze(r.scopedCtx, r.org, id, actor); err != nil {
				return err
			}
			r.advance(time.Minute)
			q, low := gen.New(r.d.Pool()), 10.0
			if err := q.UpsertCheckCurrent(context.Background(), gen.UpsertCheckCurrentParams{
				OrgID: r.org, HostID: r.host, CheckKey: checks.PluginDisk, Item: "/", Metric: "disk.used_pct", Value: &low, At: r.now,
			}); err != nil {
				return err
			}
			if err := q.MarkHostDirty(context.Background(), gen.MarkHostDirtyParams{OrgID: r.org, HostID: r.host}); err != nil {
				return err
			}
			if _, err := r.ticker.Tick(context.Background()); err != nil {
				return err
			}
			return svc.Sweep(context.Background(), time.Now())
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		// Whatever failed, nothing is half written: every alert has the
		// event that opened it, and a closed one the event that closed it.
		var torn int
		if qerr := d.Pool().QueryRow(context.Background(), `
			SELECT count(*) FROM alerts a WHERE a.org_id = $1 AND (
				NOT EXISTS (SELECT 1 FROM alert_events e WHERE e.alert_id = a.id AND e.kind = 'opened')
				OR (a.closed_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM alert_events e WHERE e.alert_id = a.id AND e.kind = 'closed')))`,
			r.org).Scan(&torn); qerr != nil || torn != 0 {
			t.Errorf("step %d failed (%.80s): %d alerts lack their opening or closing event (%v)", step, failer.FailedSQL(), torn, qerr)
		}
	})
	if steps < 30 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
