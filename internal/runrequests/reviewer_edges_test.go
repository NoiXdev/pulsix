package runrequests_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/templates"
)

func TestAChangeOfAnUnknownSubjectFails(t *testing.T) {
	w := newReviewWorld()
	err := w.reviewer.Changed(ctx, w.org, assistantchange.Change{Subject: "spaceship", ID: uuid.Must(uuid.NewV7())})
	if err == nil || !strings.Contains(err.Error(), `unknown subject "spaceship"`) {
		t.Fatalf("Changed() error = %v, want the unknown subject named", err)
	}
	if len(w.reviews.rows) != 0 || len(w.events) != 0 {
		t.Fatalf("reviews = %d, events = %d; want nothing written", len(w.reviews.rows), len(w.events))
	}
}

// A schedule of a template that cannot be read fails the change instead of
// opening a review at an unknown revision.
func TestAChangeFailsWhenTheTemplateCannotBeRead(t *testing.T) {
	w := newReviewWorld()
	gone := uuid.Must(uuid.NewV7())
	w.schedule("orphan", gone, false, "")
	err := w.reviewer.Changed(ctx, w.org, assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: gone})
	if !errors.Is(err, templates.ErrNotFound) {
		t.Fatalf("Changed() error = %v, want templates.ErrNotFound", err)
	}
	if len(w.reviews.rows) != 0 {
		t.Fatalf("reviews = %+v, want none", w.reviews.rows)
	}
}

// A stop made with an assistant token whose name is unknown is still
// shown as an assistant's, not as nobody's.
func TestAStopByAnUnnamedAssistantTokenIsMarked(t *testing.T) {
	w := newReviewWorld()
	w.pausedBy = &audit.Stopper{Assistant: true}
	s := w.schedule("weekly", w.tmplA, true, "")
	if err := w.reviewer.Changed(ctx, w.org, assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: w.tmplA}); err != nil {
		t.Fatal(err)
	}
	r := w.reviewOf(s)
	if len(r) != 1 || r[0].Review.PausedBefore == nil || r[0].Review.PausedBefore.AssistantToken != "?" || r[0].Review.PausedBefore.By != nil {
		t.Fatalf("review = %+v, want PausedBefore naming an unknown assistant token", r)
	}
}

// Without an activity history the review still remembers that the item
// had been stopped, just not by whom.
func TestAStopWithoutHistoryIsMarkedAnonymously(t *testing.T) {
	w := newReviewWorld()
	w.reviewer = runrequests.NewReviewer(w.reviews, runrequests.ReviewSources{Templates: w, Schedules: w, Triggers: worldTriggers{w}, Reach: w}, w,
		func() time.Time { return w.now }, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
	s := w.schedule("weekly", w.tmplA, true, "")
	if err := w.reviewer.Changed(ctx, w.org, assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: w.tmplA}); err != nil {
		t.Fatal(err)
	}
	r := w.reviewOf(s)
	if len(r) != 1 || r[0].Review.PausedBefore == nil || r[0].Review.PausedBefore.By != nil || r[0].Review.PausedBefore.AssistantToken != "" {
		t.Fatalf("review = %+v, want an empty PausedBefore", r)
	}
	if len(w.asked) != 1 || !strings.HasPrefix(w.asked[0], "lock ") {
		t.Fatalf("asked = %v, want only the lock and no history lookup", w.asked)
	}
}

// An open review keeps the newest MaxReviewChanges changes.
func TestAReviewKeepsOnlyTheNewestChanges(t *testing.T) {
	w := newReviewWorld()
	s := w.schedule("weekly", w.tmplA, false, "")
	for i := range runrequests.MaxReviewChanges + 3 {
		c := assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: w.tmplA, Name: "deploy",
			Fields: []assistantchange.Field{{Name: "limit", New: i}}}
		if err := w.reviewer.Changed(ctx, w.org, c); err != nil {
			t.Fatal(err)
		}
	}
	r := w.reviewOf(s)
	if len(r) != 1 {
		t.Fatalf("reviews = %d, want one open review", len(r))
	}
	changes := r[0].Review.Changes
	if len(changes) != runrequests.MaxReviewChanges {
		t.Fatalf("changes = %d, want %d", len(changes), runrequests.MaxReviewChanges)
	}
	if first, last := changes[0].Fields[0].New, changes[len(changes)-1].Fields[0].New; first != 3 || last != runrequests.MaxReviewChanges+2 {
		t.Fatalf("kept changes %v..%v, want 3..%d", first, last, runrequests.MaxReviewChanges+2)
	}
}

func TestADeletedTriggersReviewIsClosed(t *testing.T) {
	w := newReviewWorld()
	tr := w.trigger("hook", &w.tmplA, nil, true)
	if err := w.reviewer.Changed(ctx, w.org, assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: w.tmplA}); err != nil {
		t.Fatal(err)
	}
	person := uuid.Must(uuid.NewV7())
	if err := w.reviewer.TriggerDeleted(ctx, w.org, tr, person); err != nil {
		t.Fatal(err)
	}
	if r := w.reviewOf(tr); len(r) != 1 || r[0].Status != runrequests.StatusRejected || *r[0].DecidedBy != person {
		t.Fatalf("review = %+v, want it rejected by the person", r)
	}
}
