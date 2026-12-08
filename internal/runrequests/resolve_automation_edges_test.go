package runrequests_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/schedules"
	"github.com/noixdev/pulsix/internal/templates"
	"github.com/noixdev/pulsix/internal/triggers"
)

// TestTriggerRequestsWithoutATriggerSourceAreRefused: a resolver wired
// without the trigger service refuses trigger requests instead of taking
// them unchecked.
func TestTriggerRequestsWithoutATriggerSourceAreRefused(t *testing.T) {
	w := newScheduleWorld() // a resolver wired with schedules only
	r := w.resolver()
	if _, _, _, err := r.ValidateTrigger(context.Background(), id(), id(), runrequests.TriggerInput{Action: runrequests.TriggerRotate}); err == nil ||
		!strings.Contains(err.Error(), "no trigger source") {
		t.Fatalf("ValidateTrigger = %v", err)
	}
	target := id()
	req := runrequests.Request{ID: id(), Kind: runrequests.KindTrigger, Trigger: &runrequests.TriggerChange{Action: runrequests.TriggerRotate}, TargetID: &target}
	if _, err := r.ApplyTrigger(context.Background(), id(), req, runrequests.PictureTrigger{}, id()); err == nil || !strings.Contains(err.Error(), "no trigger source") {
		t.Fatalf("ApplyTrigger = %v", err)
	}
}

// TestScheduleRequestsWithoutAScheduleSourceAreRefused is the same for
// schedule requests.
func TestScheduleRequestsWithoutAScheduleSourceAreRefused(t *testing.T) {
	w := newTriggerWorld() // a resolver wired with triggers only
	r := w.resolver()
	if _, _, _, err := r.ValidateSchedule(context.Background(), id(), id(), runrequests.ScheduleInput{Action: runrequests.ScheduleResume}); err == nil ||
		!strings.Contains(err.Error(), "no schedule source") {
		t.Fatalf("ValidateSchedule = %v", err)
	}
	target := id()
	req := runrequests.Request{ID: id(), Kind: runrequests.KindSchedule, Schedule: &runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, TargetID: &target}
	if err := r.ApplySchedule(context.Background(), id(), req, runrequests.PictureSchedule{}, id()); err == nil || !strings.Contains(err.Error(), "no schedule source") {
		t.Fatalf("ApplySchedule = %v", err)
	}
}

// TestTriggerRequestRefusals: an unknown action, a rotation of a trigger
// whose template is gone, and approvals of requests that lost their trigger
// or ask to enable one under review are refused; a failure the trigger
// service does not name reaches the caller unchanged.
func TestTriggerRequestRefusals(t *testing.T) {
	w := newTriggerWorld()
	r := w.resolver()
	org := id()
	if _, _, _, err := r.ValidateTrigger(context.Background(), org, w.run, runrequests.TriggerInput{Action: "explode"}); !errors.Is(err, runrequests.ErrInvalidInput) {
		t.Fatalf("an unknown action = %v", err)
	}
	gone := id()
	orphan := w.trigs.byID[w.run]
	orphan.TemplateID = &gone
	w.trigs.byID[w.run] = orphan
	if _, _, _, err := r.ValidateTrigger(context.Background(), org, w.run, runrequests.TriggerInput{Action: runrequests.TriggerRotate, TriggerID: w.run}); !errors.Is(err, runrequests.ErrNotFound) {
		t.Fatalf("a rotation of a trigger whose template is gone = %v", err)
	}

	target := id()
	current := &runrequests.TriggerState{Revision: 4}
	for name, tc := range map[string]struct {
		req  runrequests.Request
		pic  runrequests.PictureTrigger
		want string
	}{
		"no change": {runrequests.Request{ID: id(), TargetID: &target}, runrequests.PictureTrigger{}, "has no trigger or target"},
		"no target": {runrequests.Request{ID: id(), Trigger: &runrequests.TriggerChange{Action: runrequests.TriggerCreate}}, runrequests.PictureTrigger{}, "has no trigger or target"},
		"a create without its trigger": {triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerCreate}, target, w.x),
			runrequests.PictureTrigger{}, "has no trigger"},
		"an update of a gone trigger": {triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerUpdate, Spec: w.runSpec()}, w.run, w.x),
			runrequests.PictureTrigger{}, "no longer exists"},
		"an unknown action": {triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: "explode"}, w.run, w.x),
			runrequests.PictureTrigger{Current: current}, `unknown trigger action "explode"`},
	} {
		if _, err := r.ApplyTrigger(context.Background(), org, tc.req, tc.pic, id()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: ApplyTrigger = %v, want %q", name, err, tc.want)
		}
	}

	underReview := w.trigs.byID[w.run]
	underReview.DisabledReason = triggers.DisabledForReview
	w.trigs.byID[w.run] = underReview
	enable := triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerUpdate, Spec: w.runSpec()}, w.run, w.x)
	if _, err := r.ApplyTrigger(context.Background(), org, enable, runrequests.PictureTrigger{Current: current}, id()); !errors.Is(err, runrequests.ErrInvalidInput) ||
		!strings.Contains(err.Error(), "disabled this trigger for review") || len(w.trigs.updated) != 0 {
		t.Fatalf("enabling a trigger under review = %v (updated %d)", err, len(w.trigs.updated))
	}

	down := errors.New("trigger store down")
	w.trigs.applyErr = down
	rotate := triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerRotate}, w.run, w.x)
	if _, err := r.ApplyTrigger(context.Background(), org, rotate, runrequests.PictureTrigger{Current: current}, id()); !errors.Is(err, down) {
		t.Fatalf("an unnamed failure = %v, want it unchanged", err)
	}
}

// TestTriggerPatchSetsTheDeliverySettings: a patch's signature header,
// on-active rule and rate limit replace the trigger's.
func TestTriggerPatchSetsTheDeliverySettings(t *testing.T) {
	w := newTriggerWorld()
	header, onActive, limit := "X-Hub-Signature-256", triggers.OnActiveSkip, triggers.RateLimit{Count: 9, Per: "1h"}
	ch, _, _, err := w.resolver().ValidateTrigger(context.Background(), id(), w.run, runrequests.TriggerInput{Action: runrequests.TriggerUpdate, TriggerID: w.run,
		Patch: &runrequests.TriggerPatch{SignatureHeader: &header, OnActive: &onActive, RateLimit: &limit}})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Spec.SignatureHeader != header || ch.Spec.OnActive != onActive || ch.Spec.RateLimit != limit {
		t.Fatalf("spec = %+v", ch.Spec)
	}
}

// TestScheduleRequestRefusals: updates and resumes of schedules that are
// gone, a resume of a schedule whose template is gone, unknown actions,
// and a template refusal at the approval.
func TestScheduleRequestRefusals(t *testing.T) {
	w := newScheduleWorld()
	r := w.resolver()
	org := id()
	name := "renamed"
	if _, _, _, err := r.ValidateSchedule(context.Background(), org, id(), runrequests.ScheduleInput{Action: runrequests.ScheduleUpdate,
		Patch: &runrequests.SchedulePatch{Name: &name}}); !errors.Is(err, runrequests.ErrNotFound) {
		t.Fatalf("an update of no schedule = %v", err)
	}
	if _, _, _, err := r.ValidateSchedule(context.Background(), org, w.sched, runrequests.ScheduleInput{Action: "explode"}); !errors.Is(err, runrequests.ErrInvalidInput) {
		t.Fatalf("an unknown action = %v", err)
	}
	orphan := w.scheds.byID[w.sched]
	orphan.TemplateID = id()
	w.scheds.byID[w.sched] = orphan
	if _, _, _, err := r.ValidateSchedule(context.Background(), org, w.sched, runrequests.ScheduleInput{Action: runrequests.ScheduleResume, ScheduleID: w.sched}); !errors.Is(err, runrequests.ErrNotFound) {
		t.Fatalf("a resume of a schedule whose template is gone = %v", err)
	}

	current := &runrequests.ScheduleState{Revision: 5}
	for name, tc := range map[string]struct {
		req  runrequests.Request
		pic  runrequests.PictureSchedule
		want string
	}{
		"no change":                    {runrequests.Request{ID: id()}, runrequests.PictureSchedule{}, "has no schedule or target"},
		"an update of a gone schedule": {w.request(runrequests.ScheduleChange{Action: runrequests.ScheduleUpdate, Spec: w.spec()}, w.sched), runrequests.PictureSchedule{}, "no longer exists"},
		"a resume of a gone schedule":  {w.request(runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, w.sched), runrequests.PictureSchedule{}, "no longer exists"},
		"a resume of a schedule deleted since": {w.request(runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, id()),
			runrequests.PictureSchedule{Current: current}, "schedule not found"},
		"an unknown action": {w.request(runrequests.ScheduleChange{Action: "explode"}, w.sched), runrequests.PictureSchedule{Current: current}, `unknown schedule action "explode"`},
	} {
		if err := r.ApplySchedule(context.Background(), org, tc.req, tc.pic, id()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: ApplySchedule = %v, want %q", name, err, tc.want)
		}
	}

	for _, refusal := range []error{templates.ErrNotFound, templates.ErrInvalidInput} {
		w.scheds.applyErr = refusal
		resume := w.request(runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, w.sched)
		if err := r.ApplySchedule(context.Background(), org, resume, runrequests.PictureSchedule{Current: current}, id()); !errors.Is(err, runrequests.ErrInvalidInput) {
			t.Errorf("a template refusal (%v) = %v, want ErrInvalidInput", refusal, err)
		}
	}
	w.scheds.applyErr = schedules.ErrNameTaken
	create := w.request(runrequests.ScheduleChange{Action: runrequests.ScheduleCreate, Spec: w.spec()}, id())
	if err := r.ApplySchedule(context.Background(), org, create, runrequests.PictureSchedule{}, id()); !errors.Is(err, runrequests.ErrInvalidInput) {
		t.Fatalf("a taken name = %v", err)
	}
}

// TestAutomationPicturesRefuseWhatTheyCannotShow: a picture of a trigger
// or schedule request needs its source, its change and target, and the
// template it names.
func TestAutomationPicturesRefuseWhatTheyCannotShow(t *testing.T) {
	sw, tw := newScheduleWorld(), newTriggerWorld()
	target := id()
	for name, tc := range map[string]struct {
		r    *runrequests.Resolver
		req  runrequests.Request
		want string
	}{
		"a trigger without the trigger source": {sw.resolver(),
			triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerRotate}, target, uuid.Nil), "no trigger source"},
		"a trigger request without its change": {tw.resolver(),
			runrequests.Request{ID: id(), Kind: runrequests.KindTrigger, TargetID: &target}, "has no trigger or target"},
		"a trigger request of a gone template": {tw.resolver(),
			triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerRotate}, tw.run, id()), "not found"},
		"a schedule without the schedule source": {tw.resolver(),
			runrequests.Request{ID: id(), Kind: runrequests.KindSchedule, Schedule: &runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, TargetID: &target}, "no schedule source"},
		"a schedule request without its change": {sw.resolver(),
			runrequests.Request{ID: id(), Kind: runrequests.KindSchedule, TargetID: &target}, "has no schedule or target"},
		"a schedule request of a gone template": {sw.resolver(),
			runrequests.Request{ID: id(), Kind: runrequests.KindSchedule, TemplateID: id(), Schedule: &runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, TargetID: &sw.sched}, "not found"},
	} {
		if _, err := tc.r.Picture(context.Background(), id(), tc.req); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Picture = %v, want %q", name, err, tc.want)
		}
	}
}

// TestAutomationPicturesNameWhatIsThere: a trigger created without an
// allow list shows an empty one, and a schedule whose template was swapped
// for one since deleted shows that template by its id.
func TestAutomationPicturesNameWhatIsThere(t *testing.T) {
	tw := newTriggerWorld()
	spec := tw.runSpec()
	spec.AllowCIDRs = nil
	p, err := tw.resolver().Picture(context.Background(), id(),
		triggerRequest(triggers.KindTemplateRun, runrequests.TriggerChange{Action: runrequests.TriggerCreate, Spec: spec}, id(), tw.x))
	if err != nil || p.Trigger.New == nil || p.Trigger.New.AllowCIDRs == nil || len(p.Trigger.New.AllowCIDRs) != 0 {
		t.Fatalf("picture = %+v, %v; want an empty allow list", p.Trigger, err)
	}

	sw := newScheduleWorld()
	gone := id()
	s := sw.scheds.byID[sw.sched]
	s.TemplateID = gone
	sw.scheds.byID[sw.sched] = s
	p, err = sw.resolver().Picture(context.Background(), id(), sw.request(runrequests.ScheduleChange{Action: runrequests.ScheduleResume}, sw.sched))
	if err != nil || p.Schedule.Current == nil || p.Schedule.Current.TemplateName != gone.String() {
		t.Fatalf("picture = %+v, %v; want the gone template named by its id", p.Schedule, err)
	}
}
