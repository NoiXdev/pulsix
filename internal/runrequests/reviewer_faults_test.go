package runrequests_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/schedules"
	"github.com/noixdev/pulsix/internal/templates"
	"github.com/noixdev/pulsix/internal/triggers"
)

// faults makes one named call of the review world fail (or, for the two
// locks, find nothing): what each step of the reviewer does with a source
// that fails under it.
type faults struct {
	w    *reviewWorld
	fail string
}

var errInjected = errors.New("injected")

func (f *faults) err(name string) error {
	if f.fail == name {
		return errInjected
	}
	return nil
}

// The template side.
func (f *faults) Get(ctx context.Context, org, id uuid.UUID) (templates.Template, error) {
	if err := f.err("Get"); err != nil {
		return templates.Template{}, err
	}
	return f.w.Get(ctx, org, id)
}

func (f *faults) IDsOfRepo(ctx context.Context, org, id uuid.UUID) ([]uuid.UUID, error) {
	if err := f.err("IDsOfRepo"); err != nil {
		return nil, err
	}
	return f.w.IDsOfRepo(ctx, org, id)
}

func (f *faults) IDsOfPlaybook(ctx context.Context, org, id uuid.UUID) ([]uuid.UUID, error) {
	if err := f.err("IDsOfPlaybook"); err != nil {
		return nil, err
	}
	return f.w.IDsOfPlaybook(ctx, org, id)
}

func (f *faults) IDsReaching(ctx context.Context, org uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	if err := f.err("IDsReaching"); err != nil {
		return nil, err
	}
	return f.w.IDsReaching(ctx, org, ids)
}

func (f *faults) List(ctx context.Context, org uuid.UUID) ([]templates.Template, error) {
	if err := f.err("List"); err != nil {
		return nil, err
	}
	return f.w.List(ctx, org)
}

// The reach of an inventory change.
func (f *faults) Overlap(ctx context.Context, org uuid.UUID, changed []render.Scope, scopes map[uuid.UUID]render.Scope) (map[uuid.UUID][]string, error) {
	if err := f.err("Overlap"); err != nil {
		return nil, err
	}
	return f.w.Overlap(ctx, org, changed, scopes)
}

// The history.
func (f *faults) LastActor(ctx context.Context, org uuid.UUID, objectType, objectID string, since time.Time, actions audit.StopActions) (*audit.Stopper, error) {
	if err := f.err("LastActor"); err != nil {
		return nil, err
	}
	return f.w.LastActor(ctx, org, objectType, objectID, since, actions)
}

// The audit log.
func (f *faults) Record(ctx context.Context, e audit.Event) error {
	if err := f.err("Record"); err != nil {
		return err
	}
	return f.w.Record(ctx, e)
}

// faultSchedules is the schedule side.
type faultSchedules struct{ *faults }

func (f faultSchedules) ListOfTemplates(ctx context.Context, org uuid.UUID, ids []uuid.UUID) ([]schedules.Schedule, error) {
	if err := f.err("ListOfTemplates"); err != nil {
		return nil, err
	}
	return f.w.ListOfTemplates(ctx, org, ids)
}

func (f faultSchedules) PauseForReview(ctx context.Context, org, id uuid.UUID) (schedules.Schedule, bool, error) {
	if err := f.err("PauseForReview"); err != nil {
		return schedules.Schedule{}, false, err
	}
	return f.w.PauseForReview(ctx, org, id)
}

func (f faultSchedules) LockForReview(ctx context.Context, org, id uuid.UUID) (schedules.Schedule, error) {
	if err := f.err("LockSchedule"); err != nil {
		return schedules.Schedule{}, err
	}
	if f.fail == "ScheduleGone" {
		return schedules.Schedule{}, schedules.ErrNotFound
	}
	return f.w.LockForReview(ctx, org, id)
}

// faultTriggers is the trigger side.
type faultTriggers struct{ *faults }

func (f faultTriggers) ListForReview(ctx context.Context, org uuid.UUID, ids []uuid.UUID, repo *uuid.UUID) ([]triggers.Trigger, error) {
	if err := f.err("ListForReview"); err != nil {
		return nil, err
	}
	return worldTriggers{f.w}.ListForReview(ctx, org, ids, repo)
}

func (f faultTriggers) DisableForReview(ctx context.Context, org, id uuid.UUID) (triggers.Trigger, bool, error) {
	if err := f.err("DisableForReview"); err != nil {
		return triggers.Trigger{}, false, err
	}
	return worldTriggers{f.w}.DisableForReview(ctx, org, id)
}

func (f faultTriggers) LockForReview(ctx context.Context, org, id uuid.UUID) (triggers.Trigger, error) {
	if err := f.err("LockTrigger"); err != nil {
		return triggers.Trigger{}, err
	}
	if f.fail == "TriggerGone" {
		return triggers.Trigger{}, triggers.ErrNotFound
	}
	return worldTriggers{f.w}.LockForReview(ctx, org, id)
}

// faultStore is the review store.
type faultStore struct{ *faults }

func (f faultStore) Insert(ctx context.Context, r runrequests.Request) error {
	if err := f.err("Insert"); err != nil {
		return err
	}
	return f.w.reviews.Insert(ctx, r)
}

func (f faultStore) OpenReview(ctx context.Context, org uuid.UUID, kind runrequests.Kind, target uuid.UUID, now time.Time) (runrequests.Request, error) {
	if err := f.err("OpenReview"); err != nil {
		return runrequests.Request{}, err
	}
	return f.w.reviews.OpenReview(ctx, org, kind, target, now)
}

func (f faultStore) RefreshReview(ctx context.Context, org, id uuid.UUID, change runrequests.ReviewChange, expiresAt time.Time, rev int64) error {
	if err := f.err("RefreshReview"); err != nil {
		return err
	}
	return f.w.reviews.RefreshReview(ctx, org, id, change, expiresAt, rev)
}

func (f faultStore) CloseReviews(ctx context.Context, org uuid.UUID, kind runrequests.Kind, target uuid.UUID, to runrequests.Status, by uuid.UUID, at time.Time) error {
	return f.w.reviews.CloseReviews(ctx, org, kind, target, to, by, at)
}

func (f faultStore) LatestReview(ctx context.Context, org uuid.UUID, kind runrequests.Kind, target uuid.UUID) (runrequests.Request, error) {
	if err := f.err("LatestReview"); err != nil {
		return runrequests.Request{}, err
	}
	return f.w.reviews.LatestReview(ctx, org, kind, target)
}

func (f faultStore) HasAutomation(ctx context.Context, org uuid.UUID) (bool, error) {
	if err := f.err("HasAutomation"); err != nil {
		return false, err
	}
	return f.w.reviews.HasAutomation(ctx, org)
}

// faultyReviewer is a reviewer over w whose call named fail fails.
func faultyReviewer(w *reviewWorld, fail string) *runrequests.Reviewer {
	f := &faults{w: w, fail: fail}
	return runrequests.NewReviewer(faultStore{f}, runrequests.ReviewSources{
		Templates: f, Schedules: faultSchedules{f}, Triggers: faultTriggers{f}, History: f, Reach: f,
	}, f, func() time.Time { return w.now }, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
}

// TestAReviewerStepThatFailsFailsTheChange: whichever source or store
// call of the reviewer fails, the assistant's change fails with that cause:
// named by the step where the reviewer names it, and the store's error
// unchanged where the reviewer hands it back as it is (want "").
func TestAReviewerStepThatFailsFailsTheChange(t *testing.T) {
	type world func(w *reviewWorld) assistantchange.Change
	template := func(w *reviewWorld) assistantchange.Change {
		return assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: w.tmplA, Name: "deploy"}
	}
	scheduleOnly := func(paused bool, reason string) world {
		return func(w *reviewWorld) assistantchange.Change {
			w.schedule("nightly", w.tmplA, paused, reason)
			return template(w)
		}
	}
	triggerOnly := func(enabled bool) world {
		return func(w *reviewWorld) assistantchange.Change {
			w.trigger("hook", &w.tmplA, nil, enabled)
			return template(w)
		}
	}
	inventory := func(w *reviewWorld) assistantchange.Change {
		w.schedule("nightly", w.tmplA, false, "")
		w.overlap = map[uuid.UUID][]string{w.tmplA: {"web1"}}
		return w.groupChange()
	}
	for name, tc := range map[string]struct {
		world world
		fail  string
		want  string
	}{
		"a repository's templates": {func(w *reviewWorld) assistantchange.Change {
			return assistantchange.Change{Subject: assistantchange.SubjectRepo, ID: w.repo, Name: "infra"}
		}, "IDsOfRepo", "list the repository's templates"},
		"a playbook's templates": {func(w *reviewWorld) assistantchange.Change {
			return assistantchange.Change{Subject: assistantchange.SubjectPlaybook, ID: w.playbook, Name: "site"}
		}, "IDsOfPlaybook", "list the playbook's templates"},
		"the templates starting it":            {scheduleOnly(false, ""), "IDsReaching", "list the templates that start the changed ones"},
		"the schedules to pause":               {scheduleOnly(false, ""), "ListOfTemplates", "list the schedules to pause"},
		"a schedule's lock":                    {scheduleOnly(false, ""), "LockSchedule", "lock schedule"},
		"a schedule's pause":                   {scheduleOnly(false, ""), "PauseForReview", "for review: injected"},
		"who paused a schedule":                {scheduleOnly(true, ""), "LastActor", "find who stopped schedule"},
		"a schedule's open review":             {scheduleOnly(false, ""), "OpenReview", ""},
		"a schedule's last review":             {scheduleOnly(true, schedules.PausedForReview), "LatestReview", ""},
		"a schedule's new review":              {scheduleOnly(false, ""), "Insert", "store review"},
		"the triggers to disable":              {triggerOnly(true), "ListForReview", "list the triggers to disable"},
		"a trigger's lock":                     {triggerOnly(true), "LockTrigger", "lock trigger"},
		"a trigger's disable":                  {triggerOnly(true), "DisableForReview", "for review: injected"},
		"who disabled a trigger":               {triggerOnly(false), "LastActor", "find who stopped trigger"},
		"a trigger's template revision":        {triggerOnly(true), "Get", "read template"},
		"a trigger's open review":              {triggerOnly(true), "OpenReview", ""},
		"a trigger's activity entry":           {triggerOnly(true), "Record", "record the pause: "},
		"a schedule's refreshed review":        {nil, "RefreshReview", ""},
		"whether anything runs unattended":     {inventory, "HasAutomation", "look for schedules and triggers"},
		"the templates a change may reach":     {inventory, "List", "list the templates an inventory change may reach"},
		"the hosts a change reaches":           {inventory, "Overlap", "find the hosts the inventory change reaches"},
		"the templates starting a reached one": {inventory, "IDsReaching", "list the templates that start the reached ones"},
		"the reached template's schedules":     {inventory, "ListOfTemplates", "list the schedules to pause"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newReviewWorld()
			var change assistantchange.Change
			if tc.world == nil {
				// A second change refreshes the review the first opened.
				change = scheduleOnly(false, "")(w)
				if err := w.reviewer.Changed(ctx, w.org, change); err != nil {
					t.Fatal(err)
				}
			} else {
				change = tc.world(w)
			}
			err := faultyReviewer(w, tc.fail).Changed(ctx, w.org, change)
			if !errors.Is(err, errInjected) || !strings.Contains(err.Error(), tc.want) || (tc.want == "" && err.Error() != errInjected.Error()) {
				t.Fatalf("Changed = %v, want the injected failure with %q (unchanged when empty)", err, tc.want)
			}
		})
	}
}

// TestAnItemGoneBeforeItsLockIsSkipped: a schedule or trigger deleted
// between the list and the lock is passed over, not reviewed.
func TestAnItemGoneBeforeItsLockIsSkipped(t *testing.T) {
	for _, gone := range []string{"ScheduleGone", "TriggerGone"} {
		w := newReviewWorld()
		w.schedule("nightly", w.tmplA, false, "")
		w.trigger("hook", &w.tmplA, nil, true)
		if err := faultyReviewer(w, gone).Changed(ctx, w.org, assistantchange.Change{Subject: assistantchange.SubjectTemplate, ID: w.tmplA}); err != nil {
			t.Fatalf("%s: Changed = %v", gone, err)
		}
		if len(w.reviews.rows) != 1 || len(w.events) != 1 {
			t.Fatalf("%s: %d reviews and %d events, want only the item still there reviewed", gone, len(w.reviews.rows), len(w.events))
		}
	}
}

// TestAnInventoryChangeWithoutAReachIsRefused: the reviewer cannot tell
// what an inventory change reaches without the reach source, or when the
// change names no reach; it fails the change rather than pausing nothing.
func TestAnInventoryChangeWithoutAReachIsRefused(t *testing.T) {
	w := newReviewWorld()
	w.schedule("nightly", w.tmplA, false, "")
	noReach := runrequests.NewReviewer(w.reviews, runrequests.ReviewSources{Templates: w, Schedules: w, Triggers: worldTriggers{w}, History: w}, w,
		func() time.Time { return w.now }, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
	if err := noReach.Changed(ctx, w.org, w.groupChange()); err == nil || !strings.Contains(err.Error(), "no inventory reach wired") {
		t.Fatalf("Changed without a reach source = %v, want the missing source named", err)
	}
	c := w.groupChange()
	c.Reach = nil
	if err := w.reviewer.Changed(ctx, w.org, c); err == nil || !strings.Contains(err.Error(), "names no reach") {
		t.Fatalf("Changed = %v, want the missing reach named", err)
	}
	if len(w.reviews.rows) != 0 || w.schedules[w.reviewOfSchedule()].Paused {
		t.Fatal("a refused inventory change paused something")
	}
}

func (w *reviewWorld) reviewOfSchedule() uuid.UUID {
	for id := range w.schedules {
		return id
	}
	return uuid.Nil
}
