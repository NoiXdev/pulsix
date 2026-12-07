package schedules_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/schedules"
)

// TestReviewPassThroughsAndResumeEdges: the review steps an approval takes
// reach the schedule (listed by its template, read under lock, the reason
// cleared at the approver's revision and refused at another); a schedule
// that is not paused resumes to itself, and an unknown one is not found.
func TestReviewPassThroughsAndResumeEdges(t *testing.T) {
	w := newWorld(t)
	s, err := w.svc.Create(ctx, w.org, w.actor, validInput(w.templateID))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.svc.Resume(ctx, w.org, s.ID, w.actor); err != nil || got.Paused || got.Revision != s.Revision {
		t.Fatalf("resume a running schedule = %+v, %v; want it unchanged", got, err)
	}
	if got, err := w.svc.ResumeAt(ctx, w.org, s.ID, s.Revision); err != nil || got.Paused || got.Revision != s.Revision {
		t.Fatalf("ResumeAt a running schedule = %+v, %v; want it unchanged", got, err)
	}
	if _, err := w.svc.Resume(ctx, w.org, uuid.New(), w.actor); !errors.Is(err, schedules.ErrNotFound) {
		t.Fatalf("resume an unknown schedule = %v", err)
	}

	paused, ok, err := w.svc.PauseForReview(ctx, w.org, s.ID)
	if err != nil || !ok || !paused.Paused || paused.PausedReason != schedules.PausedForReview {
		t.Fatalf("pause for review = %+v, %v, %v", paused, ok, err)
	}
	listed, err := w.svc.ListOfTemplates(ctx, w.org, []uuid.UUID{w.templateID})
	if err != nil || len(listed) != 1 || listed[0].ID != s.ID {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	locked, err := w.svc.LockForReview(ctx, w.org, s.ID)
	if err != nil || locked.Revision != paused.Revision {
		t.Fatalf("locked = %+v, %v", locked, err)
	}
	if _, err := w.svc.AcceptReviewAt(ctx, w.org, s.ID, paused.Revision-1); !errors.Is(err, schedules.ErrRevisionMismatch) {
		t.Fatalf("accept at a stale revision = %v", err)
	}
	accepted, err := w.svc.AcceptReviewAt(ctx, w.org, s.ID, paused.Revision)
	if err != nil || accepted.PausedReason != "" || !accepted.Paused {
		t.Fatalf("accepted = %+v, %v; want the reason gone and the schedule still paused", accepted, err)
	}
	if runs, err := w.svc.RunsBetween(ctx, w.org, w.now.Add(-time.Hour), w.now); err != nil || len(runs) != 0 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}
