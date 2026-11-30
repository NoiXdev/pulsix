package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Dry runs started from the run actions (backlog 2.150): a template run,
// a retry, a schedule's or a trigger's collected run started in Ansible's
// check mode, as an ordinary manual run marked check_mode (spec 2026-11-22
// §1). Every one has its own .../dry-run path and the real start routes
// take no check_mode: a manager that predates these routes answers 404
// there, never a real run, however it handles a body (fix round 1).

// startDryRunInput is the body of the routes that start only a dry run of
// a schedule, a collected trigger run or a retry: whether to show diffs.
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

// templateDryRunInput is POST .../job-templates/{id}/dry-run: the run's
// one host, if any, and whether to show diffs. No follow-ups (a dry run
// starts none) and no agent enrollment hosts (it enrols none).
type templateDryRunInput struct {
	Org  string `path:"org"`
	ID   string `path:"id"`
	Body *struct {
		_      struct{} `nullable:"true"`
		HostID string   `json:"host_id,omitempty" minLength:"1" doc:"Check this one host only; it must be among the template's targets"`
		Diff   *bool    `json:"diff,omitempty" doc:"Show the differences a task would make; true when omitted"`
	}
}

// registerRunDryRunRoutes wires the dry runs of a template and of a
// finished run's failed hosts. The schedule's and the collected trigger
// run's live with their own routes.
func registerRunDryRunRoutes(hapi huma.API, deps Deps) {
	huma.Post(hapi, "/api/v1/orgs/{org}/job-templates/{id}/dry-run", func(ctx context.Context, in *templateDryRunInput) (*jobStartOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRun)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "template id")
		if err != nil {
			return nil, err
		}
		var onlyHost *uuid.UUID
		diff := true
		if in.Body != nil {
			if in.Body.HostID != "" {
				hostID, err := parseUUID(in.Body.HostID, "host_id")
				if err != nil {
					return nil, err
				}
				onlyHost = &hostID
			}
			diff = in.Body.Diff == nil || *in.Body.Diff
		}
		actor := scope.UserID
		// A dry run enrols no agents (check runs mint no tokens, spec
		// 2026-11-25 B): no enrollment confirmation is asked for.
		created, err := deps.Jobs.EnqueueRunWith(ctx, scope.OrgID, id, jobs.RunRequest{
			Trigger: jobs.TriggerManual, Actor: &actor, OnlyHost: onlyHost, Overrides: &jobs.RunOverrides{Check: true, Diff: diff},
		})
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		summary := fmt.Sprintf("started dry run of job template %s (%d job(s))", id, len(created))
		if onlyHost != nil {
			summary = fmt.Sprintf("started dry run of job template %s on host %s (%d job(s))", id, *onlyHost, len(created))
		}
		setAuditObject(ctx, id.String(), summary)
		auditDryRunStart(ctx, diff)
		return jobStart(created), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusAccepted }, withAudit("dryRunJobTemplate", "job_template"))

	huma.Post(hapi, "/api/v1/orgs/{org}/jobs/{id}/retry-failed/dry-run", func(ctx context.Context, in *startDryRunInput) (*jobStartOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermJobsRun)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "job id")
		if err != nil {
			return nil, err
		}
		diff := in.diff()
		// A retry of a run an approved run request started repeats the
		// request's extra vars (spec 2026-11-25 A), one of a failed
		// schedule or webhook run what it kept (backlog 2.55), checked
		// again; the dry run checks the failed hosts with them.
		repeated, err := deps.RunRequests.RetryOverrides(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapRunRequestErr(ctx, err)
		}
		actor := scope.UserID
		created, err := deps.Jobs.RetryFailedWith(ctx, scope.OrgID, id, &actor, withCheck(repeated, diff), nil)
		if err != nil {
			return nil, mapJobsErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("started a dry run retrying %d failed host(s) of job %s", len(created), id))
		auditDryRunStart(ctx, diff)
		return jobStart(created), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusAccepted }, withAudit("dryRunRetryFailedJobs", "job"))
}

// withCheck is repeated (a retry's repeated extra vars, nil for none) as a
// dry run: check mode, with diff as asked.
func withCheck(repeated *jobs.RunOverrides, diff bool) *jobs.RunOverrides {
	out := jobs.RunOverrides{}
	if repeated != nil {
		out = *repeated
	}
	out.Check, out.Diff = true, diff
	return &out
}

// auditDryRunStart marks a dry run's audit row: check_mode and diff.
func auditDryRunStart(ctx context.Context, diff bool) {
	setAuditMeta(ctx, "check_mode", true)
	setAuditMeta(ctx, "diff", diff)
}
