package jobs_test

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestReaperSurvivesADatabaseFailureAtEveryStep fails each statement of a
// reaper pass in turn (testdb.QueryFailer.Sweep) over one stale claim to
// requeue, one stale claim that used up its attempts and one cancel the
// worker never confirmed. Each run is a fresh organization. A failed
// statement fails the pass with the cause, except in the two clean-ups at
// the pass's end (unreported run groups, expired kept overrides), which log
// it and pass over it after the requeue and failures stand; either way the
// next pass leaves the stale claim queued, the exhausted job errored and
// the unconfirmed cancel failed.
func TestReaperSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	queue := newTestQueue(d)
	reaper := jobs.NewReaper(queue, 0, 0)
	svc := jobs.NewService(jobs.NewSQLStore(d), queue, emptySources{}, nil, nil, nil, fakeSealer{}, time.Now, rand.Reader)
	n := 0
	var org uuid.UUID
	var stale, exhausted, cancelled uuid.UUID
	want := func(step int) {
		t.Helper()
		scoped := db.WithOrgScope(context.Background(), org)
		for id, status := range map[uuid.UUID]jobs.Status{stale: jobs.StatusQueued, exhausted: jobs.StatusError, cancelled: jobs.StatusFailed} {
			got, err := svc.Get(scoped, org, id)
			if err != nil || got.Status != status {
				t.Errorf("step %d (%.80s): job %s is %s (%v), want %s", step, failer.FailedSQL(), id, got.Status, err, status)
			}
		}
	}
	steps := failer.Sweep(t, func() func() error {
		n++
		org = seedOrg(t, gen.New(d.Pool()), "jobs-reaper-sweep-"+strconv.Itoa(n))
		zone := seedZone(t, d, org)
		stale = uuid.MustParse(claimOne(t, d, org, zone, queue).Job.GetId())
		setClaimAge(t, d, stale, 61*time.Second)
		exhausted = uuid.MustParse(claimOne(t, d, org, zone, queue).Job.GetId())
		if _, err := d.Pool().Exec(ctx, `UPDATE jobs SET attempts = 3 WHERE id = $1`, exhausted); err != nil {
			t.Fatal(err)
		}
		setClaimAge(t, d, exhausted, 61*time.Second)
		cancelled = uuid.MustParse(claimOne(t, d, org, zone, queue).Job.GetId())
		if err := svc.Cancel(db.WithOrgScope(ctx, org), org, cancelled); err != nil {
			t.Fatal(err)
		}
		queue.NoteCancelRequested(cancelled, time.Now().Add(-61*time.Second))
		return func() error {
			requeued, failed, err := reaper.Sweep(ctx)
			if err == nil && (requeued != 1 || failed != 2) {
				return errors.New("a clean pass did not requeue one job and fail two")
			}
			return err
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		if _, _, err := reaper.Sweep(ctx); err != nil {
			t.Errorf("step %d: the next pass = %v", step, err)
		}
		want(step)
	})
	want(steps)
	if steps < 10 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
