package runrequests_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/schedules"
	"github.com/noixdev/pulsix/internal/triggers"
)

// A review request missing its changes or its target is a broken row:
// its picture fails instead of showing an empty review.
func TestReviewPictureNeedsChangesAndATarget(t *testing.T) {
	w := newScheduleWorld()
	target := w.sched
	for name, req := range map[string]runrequests.Request{
		"no changes": {ID: id(), Kind: runrequests.KindScheduleReview, TemplateID: w.s, TargetID: &target},
		"no target":  {ID: id(), Kind: runrequests.KindScheduleReview, TemplateID: w.s, Review: reviewChanges(assistantchange.SubjectTemplate, w.s)},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := w.resolver().Picture(context.Background(), id(), req); err == nil || !strings.Contains(err.Error(), "has no changes or target") {
				t.Fatalf("Picture() error = %v, want the broken review named", err)
			}
		})
	}
}

// A resolver wired without the schedule or trigger source refuses those
// reviews rather than panicking.
func TestReviewNeedsItsItemsSource(t *testing.T) {
	ctx := context.Background()
	sw, tw := newScheduleWorld(), newTriggerWorld()
	sched, trig := sw.sched, tw.sync

	scheduleReview := runrequests.Request{ID: id(), Kind: runrequests.KindScheduleReview, TemplateID: sw.s, TargetID: &sched, Review: reviewChanges(assistantchange.SubjectTemplate, sw.s)}
	if _, err := tw.resolver().Picture(ctx, id(), scheduleReview); err == nil || !strings.Contains(err.Error(), "no schedule source") {
		t.Fatalf("schedule review picture without schedules = %v", err)
	}
	if err := tw.resolver().ApplyReview(ctx, id(), scheduleReview, runrequests.PictureReview{PausedForReview: true, Schedule: &runrequests.ScheduleState{}}, id()); err == nil || !strings.Contains(err.Error(), "no schedule source") {
		t.Fatalf("schedule review apply without schedules = %v", err)
	}

	triggerReview := runrequests.Request{ID: id(), Kind: runrequests.KindTriggerReview, TargetID: &trig, Review: reviewChanges(assistantchange.SubjectRepo, tw.repo)}
	if _, err := sw.resolver().Picture(ctx, id(), triggerReview); err == nil || !strings.Contains(err.Error(), "no trigger source") {
		t.Fatalf("trigger review picture without triggers = %v", err)
	}
	if err := sw.resolver().ApplyReview(ctx, id(), triggerReview, runrequests.PictureReview{PausedForReview: true, Trigger: &runrequests.TriggerState{}}, id()); err == nil || !strings.Contains(err.Error(), "no trigger source") {
		t.Fatalf("trigger review apply without triggers = %v", err)
	}
}

func TestApplyReviewRefusals(t *testing.T) {
	ctx := context.Background()
	target := uuid.Must(uuid.NewV7())
	req := runrequests.Request{ID: id(), Kind: runrequests.KindScheduleReview, TargetID: &target}

	if err := newScheduleWorld().resolver().ApplyReview(ctx, id(), runrequests.Request{ID: id()}, runrequests.PictureReview{PausedForReview: true}, id()); err == nil || !strings.Contains(err.Error(), "has no target") {
		t.Fatalf("ApplyReview(no target) = %v", err)
	}
	// Stopped for review but showing neither item: nothing is left to resume.
	if err := newScheduleWorld().resolver().ApplyReview(ctx, id(), req, runrequests.PictureReview{PausedForReview: true}, id()); !errors.Is(err, runrequests.ErrInvalidInput) {
		t.Fatalf("ApplyReview(no item) = %v, want ErrInvalidInput", err)
	}

	schedule := runrequests.PictureReview{PausedForReview: true, Schedule: &runrequests.ScheduleState{Revision: 3}}
	trigger := runrequests.PictureReview{PausedForReview: true, Trigger: &runrequests.TriggerState{Revision: 3}}
	tests := []struct {
		name    string
		review  runrequests.PictureReview
		err     error
		wantIs  error
		wantMsg string
	}{
		{"schedule deleted meanwhile", schedule, schedules.ErrNotFound, runrequests.ErrInvalidInput, "no longer exists"},
		{"schedule changed meanwhile", schedule, schedules.ErrRevisionMismatch, runrequests.ErrChanged, ""},
		{"trigger deleted meanwhile", trigger, triggers.ErrNotFound, runrequests.ErrInvalidInput, "no longer exists"},
		{"trigger changed meanwhile", trigger, triggers.ErrRevisionMismatch, runrequests.ErrChanged, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sw, tw := newScheduleWorld(), newTriggerWorld()
			sw.scheds.applyErr, tw.trigs.applyErr = tt.err, tt.err
			r := sw.resolver()
			if tt.review.Trigger != nil {
				r = tw.resolver()
			}
			err := r.ApplyReview(ctx, id(), req, tt.review, id())
			if !errors.Is(err, tt.wantIs) || !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("ApplyReview() error = %v, want %v containing %q", err, tt.wantIs, tt.wantMsg)
			}
		})
	}
}
