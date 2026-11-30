package triggers

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/jobs"
)

// DryRunPending starts a dry run of the trigger's collected run as the
// person actor (backlog 2.150): its template in Ansible's check mode with
// the collected values (untrusted, as the real start passes them, and
// checked against the run's secrets the same way); diff asks for --diff.
// The collected run is locked while the dry run is enqueued and then left
// as it was: it keeps waiting, its deliveries untouched, and starts for
// real at its time. A dry run is an ordinary manual run (spec 2026-11-22
// §1). ErrNothingPending when none waits; ErrNoDryRun for a repository
// sync, a disabled trigger or values the start would refuse.
func (s *Service) DryRunPending(ctx context.Context, orgID, id, actor uuid.UUID, diff bool) ([]jobs.Job, error) {
	t, err := s.d.Store.Get(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if t.Kind != KindTemplateRun {
		return nil, fmt.Errorf("%w: a repository sync has no dry run", ErrNoDryRun)
	}
	if s.d.Pending == nil {
		return nil, ErrNothingPending
	}
	var started []jobs.Job
	var startErr error
	_, err = s.d.Pending.FirePending(ctx, orgID, id, func(ctx context.Context, r DueRun) Firing {
		started, startErr = s.dryRun(ctx, r, actor, diff)
		return Firing{Keep: true}
	})
	if err != nil {
		return nil, err
	}
	return started, startErr
}

// errDryRunPanicked is what a dry run answers when its start panicked;
// the detail goes to the manager log, never to the caller.
var errDryRunPanicked = errors.New("starting the dry run failed (see the manager log)")

// dryRun enqueues the check-mode run of the locked collected run r. A
// panic is recovered as fire recovers one: logged with its stack, answered
// as an error, the collected run left as it was.
func (s *Service) dryRun(ctx context.Context, r DueRun, actor uuid.UUID, diff bool) (started []jobs.Job, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			s.d.Log.ErrorContext(context.WithoutCancel(ctx), "starting a dry run of a collected webhook run panicked", "trigger", r.Trigger.ID, "org", r.Trigger.OrgID,
				"panic", rec, "stack", string(debug.Stack()))
			started, err = nil, errDryRunPanicked
		}
	}()
	t := r.Trigger
	if !t.Enabled {
		return nil, fmt.Errorf("%w: the trigger is disabled", ErrNoDryRun)
	}
	ctx = db.WithOrgScope(ctx, t.OrgID)
	ov, err := s.openPending(r)
	if err != nil {
		return nil, err
	}
	field, err := s.refuseSecretShadows(ctx, t, ov)
	if err != nil {
		if field != "" {
			return nil, fmt.Errorf("%w: %w", ErrNoDryRun, err)
		}
		return nil, fmt.Errorf("check the collected values against the run's secrets: %w", err)
	}
	run := webhookOverrides(ov)
	if run == nil {
		run = &jobs.RunOverrides{}
	}
	run.Check, run.Diff = true, diff
	return s.d.Runs.EnqueueRunWith(ctx, t.OrgID, *t.TemplateID, jobs.RunRequest{Trigger: jobs.TriggerManual, Actor: &actor, Overrides: run})
}
