package runrequests

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
)

// repeatedOverrides is what a retry of a job of run group group repeats of
// the request that started the run (spec 2026-11-25 A, final review M1): its
// extra vars. The rest of its overrides is spent already: the hosts and the
// limit narrowed the run, and the retry runs on its failed hosts only, which
// lie inside them; a dry run is never retried. A retry request stores what
// it repeats, so a retry of that retry repeats it again. nil when the run
// came from no request or the request set no extra vars.
func (s *Service) repeatedOverrides(ctx context.Context, orgID, group uuid.UUID) (*Overrides, error) {
	orig, err := s.store.ByRunGroup(ctx, orgID, group)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up the retried run's request: %w", err)
	}
	if orig.Overrides == nil || len(orig.Overrides.ExtraVars) == 0 {
		return nil, nil
	}
	return &Overrides{ExtraVars: maps.Clone(orig.Overrides.ExtraVars)}, nil
}

// RetryOverrides is what a person's direct retry of jobID repeats (the
// retry route and its dry run, jobs.Service.RetryFailedWith): the extra
// vars of the run request that started its run, or else the limit and
// extra vars a failed schedule or webhook run kept for its retry (backlog
// 2.55), checked against the template and the retry's hosts as they are
// now, as the retry's run overrides; nil when there are none. A job that
// cannot be retried has none here: the retry itself then says why, as it
// always did.
func (s *Service) RetryOverrides(ctx context.Context, orgID, jobID uuid.UUID) (*jobs.RunOverrides, error) {
	_, group, _, err := s.validator.ValidateRetry(ctx, orgID, jobID)
	if err != nil {
		return nil, nil //nolint:nilerr // the retry route reports the job's own refusal
	}
	ov, err := s.repeatedOverrides(ctx, orgID, group)
	if err != nil {
		return nil, err
	}
	if ov == nil {
		run, err := s.validator.KeptRetryOverrides(ctx, orgID, jobID)
		if errors.Is(err, ErrInvalidInput) {
			return nil, &RetryVarsError{Reason: strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": "), Kept: true}
		}
		return run, err
	}
	run, err := s.validator.RetryRunOverrides(ctx, orgID, jobID, ov)
	if errors.Is(err, ErrInvalidInput) {
		return nil, &RetryVarsError{Reason: strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": ")}
	}
	return run, err
}

// KeptRefusalRemedy ends a refusal of kept values: how to run with the
// template's own values instead.
const KeptRefusalRemedy = "to run with the template's own values, start the template directly"

// RetryVarsError refuses a person's retry whose repeated values (the
// original run's, RetryOverrides) are no longer allowed; Reason names the
// variable and the rule, never a value. Kept says they are what a
// schedule or webhook run kept for its retry. It is an ErrInvalidInput.
type RetryVarsError struct {
	Reason string
	Kept   bool
}

func (e *RetryVarsError) Error() string {
	if e.Kept {
		// The refusal says what to do (fix round 1 F6): the retry never
		// falls back to the template's values on its own.
		return "the limit and extra variables the run kept for its retry are no longer allowed: " + e.Reason +
			"; " + KeptRefusalRemedy
	}
	return "the extra variables of the run this retries are no longer allowed: " + e.Reason
}

// Is makes errors.Is(err, ErrInvalidInput) hold.
func (e *RetryVarsError) Is(target error) bool { return target == ErrInvalidInput }

// RetryRunOverrides implements Validator: ov's extra vars pass the checks a
// run's do (checkOverrides, checkSecretShadows on the retry's failed hosts)
// and travel Untrusted, like the original run's did.
func (r *Resolver) RetryRunOverrides(ctx context.Context, orgID, jobID uuid.UUID, ov *Overrides) (*jobs.RunOverrides, error) {
	if ov == nil || len(ov.ExtraVars) == 0 {
		return nil, nil
	}
	templateID, _, failed, err := r.src.Jobs.RetryTargets(ctx, orgID, jobID)
	if err != nil {
		return nil, mapNotFound(err)
	}
	tmpl, err := r.src.Templates.Get(ctx, orgID, templateID)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if err := r.checkOverrides(ctx, orgID, tmpl, ov); err != nil {
		return nil, err
	}
	if err := r.checkSecretShadows(ctx, orgID, tmpl, ov, failed); err != nil {
		return nil, err
	}
	return &jobs.RunOverrides{ExtraVars: maps.Clone(ov.ExtraVars), Untrusted: true, UntrustedSource: jobs.UntrustedFromRunRequest}, nil
}
