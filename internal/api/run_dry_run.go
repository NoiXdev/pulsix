package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
)

// Dry runs started from the run routes themselves (backlog 2.150): a
// template run, a retry, a schedule's or a trigger's collected run started
// in Ansible's check mode, as an ordinary manual run marked check_mode
// (spec 2026-11-22 §1).

// startDryRunInput is the body of the routes that only start a dry run
// (a schedule's, a trigger's collected run): whether to show diffs.
type startDryRunInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body *struct {
		_    struct{} `nullable:"true"`
		Diff *bool    `json:"diff,omitempty" doc:"Show the differences a task would make; true when omitted"`
	}
}

// diff is the body's diff flag, true when left out.
func (in *startDryRunInput) diff() bool {
	return in.Body == nil || in.Body.Diff == nil || *in.Body.Diff
}

// dryRunOverrides turns a body's check_mode and diff into the run's
// overrides: nil for a real run, diff on unless turned off. A diff without
// check_mode is refused (it applies only to a dry run).
func dryRunOverrides(check bool, diff *bool) (*jobs.RunOverrides, error) {
	if !check {
		if diff != nil {
			return nil, huma.Error422UnprocessableEntity("diff only applies to a dry run (check_mode)",
				&huma.ErrorDetail{Location: "body.diff", Message: "diff only applies to a dry run (check_mode)"})
		}
		return nil, nil
	}
	return &jobs.RunOverrides{Check: true, Diff: diff == nil || *diff}, nil
}

// withCheck is repeated (a retry's repeated extra vars, nil for none) with
// check's dry-run flags; check nil leaves it as it is.
func withCheck(repeated, check *jobs.RunOverrides) *jobs.RunOverrides {
	if check == nil {
		return repeated
	}
	if repeated == nil {
		return check
	}
	out := *repeated
	out.Check, out.Diff = check.Check, check.Diff
	return &out
}

// auditDryRunStart marks a start's audit row as a dry run; a real start
// (ov without Check) is left as it was.
func auditDryRunStart(ctx context.Context, ov *jobs.RunOverrides) {
	if ov == nil || !ov.Check {
		return
	}
	setAuditMeta(ctx, "check_mode", true)
	setAuditMeta(ctx, "diff", ov.Diff)
}

// confirmRunEnrollment is the template run's agent enrollment check: a
// dry run enrols no agents (check runs mint no tokens, spec 2026-11-25 B),
// so it asks for no confirmation and refuses a confirmed host list.
func confirmRunEnrollment(ctx context.Context, deps Deps, scope Scope, templateID uuid.UUID, onlyHost *uuid.UUID, confirmed *[]uuid.UUID, check *jobs.RunOverrides) ([]uuid.UUID, error) {
	if check != nil {
		return nil, refuseDryRunEnrollment(confirmed)
	}
	enroll, err := deps.AgentEnroll.ConfirmRun(ctx, scope.OrgID, templateID, onlyHost, confirmed, mayEnrolAgents(scope))
	if err != nil {
		return nil, mapEnrollErr(ctx, err)
	}
	return enroll, nil
}

// confirmRetryEnrollment is confirmRunEnrollment for a retry of jobID.
func confirmRetryEnrollment(ctx context.Context, deps Deps, scope Scope, jobID uuid.UUID, confirmed *[]uuid.UUID, check *jobs.RunOverrides) ([]uuid.UUID, error) {
	if check != nil {
		return nil, refuseDryRunEnrollment(confirmed)
	}
	enroll, err := deps.AgentEnroll.ConfirmRetry(ctx, scope.OrgID, jobID, confirmed, mayEnrolAgents(scope))
	if err != nil {
		return nil, mapEnrollErr(ctx, err)
	}
	return enroll, nil
}

func refuseDryRunEnrollment(confirmed *[]uuid.UUID) error {
	if confirmed == nil {
		return nil
	}
	const msg = "a dry run enrols no agents: leave enroll_host_ids out"
	return huma.Error422UnprocessableEntity(msg, &huma.ErrorDetail{Location: "body.enroll_host_ids", Message: msg})
}

// startKind is how an audit summary names a start: "run" or "dry run".
func startKind(ov *jobs.RunOverrides) string {
	if ov != nil && ov.Check {
		return "dry run"
	}
	return "run"
}
