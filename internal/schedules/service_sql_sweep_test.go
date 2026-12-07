package schedules_test

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/schedules"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// a schedule's life in turn (testdb.QueryFailer.Sweep), on the real
// store: a schedule is created, read, listed, updated, paused and
// resumed, run now, made due and decided by a tick, its runs read, and
// deleted. Each run is a fresh organization. A failed statement fails its
// call with the cause, or is one the tick logs and leaves the schedule
// due for; then the run goes on to the delete.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := schedules.NewSQLStore(d)
	now := time.Date(2026, 9, 18, 10, 0, 0, 0, time.UTC)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := schedules.NewService(st, &fakeTemplates{}, &fakeRuns{}, &fakeAudit{}, func() time.Time { return now }, rand.Reader, quiet)
	ticker := schedules.NewTicker(svc, schedules.NewDueSQLStore(d, rand.Reader, quiet), 15*time.Second, func() time.Time { return now }, nil, quiet)
	actor := uuid.Must(uuid.NewV7())
	input := func(template uuid.UUID, name string) schedules.Input {
		return schedules.Input{TemplateID: template, Name: name, Mode: schedules.ModeCron, Cron: "0 * * * *", Timezone: "UTC",
			Guards: schedules.Guards{Overlap: schedules.OverlapSkip, CatchUp: schedules.CatchUp{Window: "1h"}}}
	}
	n := 0
	var org uuid.UUID
	steps := failer.Sweep(t, func() func() error {
		n++
		var template uuid.UUID
		org, template = seedTemplate(t, d, "sched-sweep-"+strconv.Itoa(n))
		ctx := db.WithOrgScope(context.Background(), org)
		return func() error {
			sch, err := svc.Create(ctx, org, actor, input(template, "hourly"))
			if err != nil {
				return err
			}
			if _, err := svc.Get(ctx, org, sch.ID); err != nil {
				return err
			}
			if _, _, err := svc.List(ctx, org, nil); err != nil {
				return err
			}
			if _, err := svc.ListOfTemplates(ctx, org, []uuid.UUID{template}); err != nil {
				return err
			}
			if sch, err = svc.Update(ctx, org, sch.ID, sch.Revision, input(template, "hourly-2")); err != nil {
				return err
			}
			if sch, err = svc.Pause(ctx, org, sch.ID); err != nil {
				return err
			}
			if sch, err = svc.Resume(ctx, org, sch.ID, actor); err != nil {
				return err
			}
			if _, err := svc.RunNow(ctx, org, sch.ID, actor); err != nil {
				return err
			}
			if _, err := d.Pool().Exec(context.Background(), `UPDATE schedules SET next_run_at = $2 WHERE id = $1`, sch.ID, now.Add(-5*time.Second)); err != nil {
				return err
			}
			if _, err := ticker.Tick(context.Background()); err != nil {
				return err
			}
			if _, err := svc.Runs(ctx, org, sch.ID, 10); err != nil {
				return err
			}
			if _, err := svc.RunsBetween(ctx, org, now.Add(-time.Hour), now.Add(time.Hour)); err != nil {
				return err
			}
			if _, err := svc.PauseAll(ctx, org); err != nil {
				return err
			}
			return svc.DeleteBy(ctx, org, sch.ID, actor)
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		if err != nil {
			return
		}
		// Passed over (the tick leaves a failed schedule due): the run
		// went on to the delete.
		var left int
		if qerr := d.Pool().QueryRow(context.Background(), `SELECT count(*) FROM schedules WHERE org_id = $1`, org).Scan(&left); qerr != nil || left != 0 {
			t.Errorf("step %d failed (%.80s) and was passed over, but %d schedules are left (%v)", step, failer.FailedSQL(), left, qerr)
		}
	})
	if steps < 25 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
