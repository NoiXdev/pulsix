package runrequests_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// TestSQLStoreReviewEdges: an organization with a template but no
// schedule or trigger has no automation to review; no targets need no
// query; a change that cannot be encoded is refused before the write.
func TestSQLStoreReviewEdges(t *testing.T) {
	d := testdb.Open(t)
	f := newSQLFixture(t, d, "runreq-review-edges")
	store := runrequests.NewSQLStore(d)

	if has, err := store.HasAutomation(f.ctx, f.org); err != nil || has {
		t.Fatalf("HasAutomation() = %v, %v; want false for an organization without schedules or triggers", has, err)
	}
	if got, err := store.LatestReviews(f.ctx, f.org, runrequests.KindScheduleReview, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("LatestReviews(no targets) = %v, %v; want an empty map", got, err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	r := f.review(uuid.Must(uuid.NewV7()), nil, now)
	if err := store.Insert(f.ctx, r); err != nil {
		t.Fatal(err)
	}
	bad := runrequests.ReviewChange{Changes: []assistantchange.Change{{Subject: assistantchange.SubjectTemplate,
		Fields: []assistantchange.Field{{Name: "limit", New: make(chan int)}}}}}
	if err := store.RefreshReview(f.ctx, f.org, r.ID, bad, now.Add(time.Hour), 9); err == nil {
		t.Fatal("RefreshReview() error = nil, want an encoding error")
	}
	got, err := store.Get(f.ctx, f.org, r.ID)
	if err != nil || len(got.Review.Changes) != 1 || got.TemplateRevision == 9 {
		t.Fatalf("Get() = %+v, %v; want the review untouched", got, err)
	}
}

// TestSQLStoreReviewsSurfaceDatabaseFailures: a failed read is an error,
// never "no open review" (which would open a second one) or "no
// automation" (which would skip the review).
func TestSQLStoreReviewsSurfaceDatabaseFailures(t *testing.T) {
	store := runrequests.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, target := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	now := time.Now()

	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"OpenReview", "get open review: ", func() error {
			_, err := store.OpenReview(dead, org, runrequests.KindScheduleReview, target, now)
			return err
		}},
		{"RefreshReview", "refresh review: ", func() error {
			return store.RefreshReview(dead, org, target, runrequests.ReviewChange{}, now, 1)
		}},
		{"LatestReview", "get latest review: ", func() error {
			_, err := store.LatestReview(dead, org, runrequests.KindScheduleReview, target)
			return err
		}},
		{"OpenChangeReviews", "list open change reviews: ", func() error { _, err := store.OpenChangeReviews(dead, org, &target, nil, time.Now()); return err }},
		{"CloseReviews", "close reviews: ", func() error {
			return store.CloseReviews(dead, org, runrequests.KindScheduleReview, target, runrequests.StatusRejected, uuid.Nil, now)
		}},
		{"LatestReviews", "list latest reviews: ", func() error {
			_, err := store.LatestReviews(dead, org, runrequests.KindScheduleReview, []uuid.UUID{target})
			return err
		}},
		{"HasAutomation", "look for schedules and triggers: ", func() error { _, err := store.HasAutomation(dead, org); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
