package api

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/runrequests"
)

// TestReviewApprovalSummary: the approval's audit line names the item, and
// says so when the item was no longer paused for the review, because the
// approval then changed nothing about it.
func TestReviewApprovalSummary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		paused bool
		want   string
	}{
		{"still paused", true, "approved review request (schedule s-1)"},
		{"resumed meanwhile", false, "approved review request (schedule s-1; it was no longer paused for review)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := reviewApprovalSummary(runrequests.Approved{Review: &runrequests.PictureReview{Item: "schedule", ItemID: "s-1", PausedForReview: tc.paused}})
			if got != tc.want {
				t.Fatalf("summary = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestLatestReviewsWithoutAnythingToLookUp: no items, or no run request
// service wired, is no links and no lookup.
func TestLatestReviewsWithoutAnythingToLookUp(t *testing.T) {
	if got := latestReviews(context.Background(), Deps{}, uuid.New(), runrequests.KindScheduleReview, []uuid.UUID{uuid.New()}); got != nil {
		t.Fatalf("without the service = %v, want nil", got)
	}
	if got := latestReviews(context.Background(), Deps{RunRequests: &runrequests.Service{}}, uuid.New(), runrequests.KindScheduleReview, nil); got != nil {
		t.Fatalf("without items = %v, want nil", got)
	}
}
