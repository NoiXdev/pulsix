package runrequests_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// TestSQLStoreReportsEveryStatementFailure fails each statement of each
// store method in turn (testdb.QueryFailer.SweepEach): every failure comes
// back to the caller carrying its cause, none is taken for "not found" or
// an empty answer.
func TestSQLStoreReportsEveryStatementFailure(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	f := newSQLFixture(t, d, "runreq-sweep")
	store := runrequests.NewSQLStore(d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tok := uuid.Must(uuid.NewV7())
	newRequest := func() runrequests.Request {
		return runrequests.Request{
			ID: uuid.Must(uuid.NewV7()), OrgID: f.org, Kind: runrequests.KindRun, TemplateID: f.template, TemplateRevision: 1,
			Reason: "sweep", RequestedByUser: f.user, RequestedByToken: &tok, Status: runrequests.StatusPending,
			ExpiresAt: now.Add(time.Hour), CreatedAt: now, Overrides: &runrequests.Overrides{Check: true},
		}
	}
	r := newRequest()
	if err := store.Insert(f.ctx, r); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Decide(f.ctx, f.org, r.ID, runrequests.StatusApproved, f.user, now, "fp", jobs.ApprovedRun{}, &runrequests.FollowUpBindings{}); err != nil || !ok {
		t.Fatalf("Decide = %v, %v", ok, err)
	}
	pending := newRequest()
	if err := store.Insert(f.ctx, pending); err != nil {
		t.Fatal(err)
	}
	target := uuid.Must(uuid.NewV7())
	steps := failer.SweepEach(t, map[string]func() error{
		"Insert":       func() error { return store.Insert(f.ctx, newRequest()) },
		"InsertCapped": func() error { return store.InsertCapped(f.ctx, newRequest(), 1000, now) },
		"Get":          func() error { _, err := store.Get(f.ctx, f.org, r.ID); return err },
		"List":         func() error { _, err := store.List(f.ctx, f.org, nil, now); return err },
		"CountPending": func() error { _, err := store.CountPending(f.ctx, f.org, &tok, now); return err },
		"Tokens":       func() error { _, err := store.Tokens(f.ctx, f.org, []uuid.UUID{tok}); return err },
		"Decide": func() error {
			_, err := store.Decide(f.ctx, f.org, pending.ID, runrequests.StatusRejected, f.user, now, "", jobs.ApprovedRun{}, nil)
			return err
		},
		"RevertToPending": func() error { return store.RevertToPending(f.ctx, f.org, uuid.Must(uuid.NewV7())) },
		"ByRunGroup":      func() error { _, err := store.ByRunGroup(f.ctx, f.org, r.ID); return err },
		"FollowUpOrigin": func() error {
			_, err := store.FollowUpOrigin(f.ctx, f.org, r.ID, f.template)
			return ignoreNotFound(err)
		},
		"LockStatusByRunGroup": func() error {
			return store.InTx(f.ctx, f.org, func(ctx context.Context) error {
				_, err := store.LockStatusByRunGroup(ctx, f.org, r.ID)
				return err
			})
		},
		"ListWaitingFor": func() error { _, err := store.ListWaitingFor(f.ctx, uuid.Must(uuid.NewV7())); return err },
		"ListDueWaiting": func() error { _, err := store.ListDueWaiting(f.ctx, now); return err },
		"EndWait": func() error {
			_, err := store.EndWait(f.ctx, f.org, uuid.Must(uuid.NewV7()), runrequests.StatusPending, now, "")
			return err
		},
		"OpenReview": func() error {
			_, err := store.OpenReview(f.ctx, f.org, runrequests.KindScheduleReview, target, now)
			return ignoreNotFound(err)
		},
		"RefreshReview": func() error {
			return ignoreNotFound(store.RefreshReview(f.ctx, f.org, pending.ID, runrequests.ReviewChange{}, now, 1))
		},
		"LatestReview": func() error {
			_, err := store.LatestReview(f.ctx, f.org, runrequests.KindScheduleReview, target)
			return ignoreNotFound(err)
		},
		"OpenChangeReviews": func() error {
			_, err := store.OpenChangeReviews(f.ctx, f.org, &f.template, nil, time.Now())
			return err
		},
		"CloseReviews": func() error {
			return store.CloseReviews(f.ctx, f.org, runrequests.KindScheduleReview, target, runrequests.StatusApproved, f.user, now)
		},
		"LatestReviews": func() error {
			_, err := store.LatestReviews(f.ctx, f.org, runrequests.KindScheduleReview, []uuid.UUID{target})
			return err
		},
		"HasAutomation": func() error { _, err := store.HasAutomation(f.ctx, f.org); return err },
	})
	for name, n := range steps {
		if n == 0 {
			t.Errorf("%s ran no statement", name)
		}
	}
}

// ignoreNotFound is nil for runrequests.ErrNotFound, the clean answer of a
// lookup that finds nothing.
func ignoreNotFound(err error) error {
	if errors.Is(err, runrequests.ErrNotFound) {
		return nil
	}
	return err
}
