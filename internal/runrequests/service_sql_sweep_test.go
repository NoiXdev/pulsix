package runrequests_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// a run request's life in turn (testdb.QueryFailer.Sweep), on the real
// store: a token asks for a run, which is listed, counted, read and
// approved, its claim checked and confirmed; a second request is
// rejected; the sweeper runs. Each run is a fresh organization. A failed
// statement fails its call with the cause, or is one after a committed
// write that the call logs and passes over; then the run goes on and ends
// as a clean one does.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	store := runrequests.NewSQLStore(d)
	n := 0
	var f sqlFixture
	steps := failer.Sweep(t, func() func() error {
		n++
		f = newSQLFixture(t, d, "runreq-svc-sweep-"+strconv.Itoa(n))
		enq := &fakeEnqueuer{group: uuid.Must(uuid.NewV7())}
		svc := runrequests.NewService(store, &fakePictures{p: runrequests.Picture{TemplateName: "deploy"}}, enq,
			&fakeValidator{template: f.template}, &fakeSyncer{}, &fakeAutomation{template: f.template}, time.Now, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
		tok := uuid.Must(uuid.NewV7())
		return func() error {
			r, err := svc.Create(f.ctx, f.org, runrequests.CreateInput{Kind: runrequests.KindRun, TemplateID: f.template, Reason: "deploy", RequestedByUser: f.user, RequestedByToken: &tok})
			if err != nil {
				return err
			}
			if _, err := svc.List(f.ctx, f.org, nil); err != nil {
				return err
			}
			if _, err := svc.PendingCount(f.ctx, f.org); err != nil {
				return err
			}
			if _, err := svc.Status(f.ctx, f.org, r.ID); err != nil {
				return err
			}
			if _, err := svc.Lookup(f.ctx, f.org, r.ID); err != nil {
				return err
			}
			_, _, fp, err := svc.Get(f.ctx, f.org, r.ID)
			if err != nil {
				return err
			}
			if _, err := svc.Approve(f.ctx, f.org, r.ID, f.user, fp, nil, false); err != nil {
				return err
			}
			// A claim the approval does not cover is refused; only a
			// failure ends the run.
			if err := svc.CheckRunClaim(f.ctx, f.org, r.ID, jobs.ApprovedRun{}); errors.Is(err, context.Canceled) {
				return err
			}
			if _, err := svc.ConfirmWithdrawn(f.ctx, f.org, r.ID); err != nil {
				return err
			}
			if _, err := svc.CreatedByToken(f.ctx, f.org, r.ID, tok); err != nil {
				return err
			}
			other, err := svc.Create(f.ctx, f.org, runrequests.CreateInput{Kind: runrequests.KindRun, TemplateID: f.template, Reason: "later", RequestedByUser: f.user})
			if err != nil {
				return err
			}
			if _, err := svc.Reject(f.ctx, f.org, other.ID, f.user); err != nil {
				return err
			}
			if _, err := svc.LatestReviews(f.ctx, f.org, runrequests.KindScheduleReview, []uuid.UUID{f.template}); err != nil {
				return err
			}
			return svc.Sweep(context.Background())
		}
	}, func(step int, err error) {
		// A failure after a committed write (the token names a created
		// request is shown with) is logged and passed over.
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		if err != nil {
			return
		}
		// Passed over: the run went on to the end, so the first request
		// is approved and the second rejected.
		list, lerr := store.List(f.ctx, f.org, nil, time.Now())
		got := map[runrequests.Status]int{}
		for _, r := range list {
			got[r.Status]++
		}
		if lerr != nil || len(list) != 2 || got[runrequests.StatusApproved] != 1 || got[runrequests.StatusRejected] != 1 {
			t.Errorf("step %d failed (%.80s) and was passed over, but the requests end as %v, %v; want one approved, one rejected", step, failer.FailedSQL(), got, lerr)
		}
	})
	if steps < 15 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
