package runrequests

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/templates"
)

// KeptRetryOverrides implements Validator (backlog 2.55): the limit and
// extra vars a failed schedule or webhook run kept for its retry, checked
// again as when they arrived. An untrusted part (a webhook's, an approved
// schedule request's) passes the template's override checks with secrets
// refused and the limit held to plain host patterns, and untrusted extra
// vars may not shadow a secret of the retry's failed hosts (2.139); a
// person's schedule values pass the template's checks as a person's. The
// values come back with their marks and recorded source, so the claim
// judges them as before. nil when the run kept nothing.
func (r *Resolver) KeptRetryOverrides(ctx context.Context, orgID, jobID uuid.UUID) (*jobs.RunOverrides, error) {
	if r.src.KeptOverrides == nil {
		return nil, nil
	}
	kept, err := r.src.KeptOverrides.KeptOverrides(ctx, orgID, jobID)
	if err != nil {
		return nil, mapNotFound(err)
	}
	if kept == nil {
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
	if r.src.Overrides == nil {
		return nil, errNoOverrideValidator
	}
	varsUntrusted, limitUntrusted := kept.Untrusted || kept.UntrustedVars, kept.Untrusted || kept.UntrustedLimit
	if _, err := r.src.Overrides.ValidateOverrides(ctx, orgID, tmpl.ID, templates.Overrides{Limit: kept.Limit, ExtraVars: kept.ExtraVars},
		templates.OverrideOptions{RefuseSecrets: varsUntrusted, StrictLimit: limitUntrusted}); err != nil {
		if errors.Is(err, templates.ErrNotFound) {
			return nil, mapNotFound(err)
		}
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	if varsUntrusted {
		if err := r.checkSecretShadows(ctx, orgID, tmpl, &Overrides{ExtraVars: kept.ExtraVars}, failed); err != nil {
			return nil, err
		}
	}
	return kept, nil
}
