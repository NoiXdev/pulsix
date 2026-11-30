package runrequests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/templates"
)

// KeptRetryOverrides implements Validator (backlog 2.55): the limit and
// extra vars a failed schedule or webhook run kept for its retry, checked
// again as when they arrived. An untrusted part (a webhook's, an approved
// schedule request's) passes the template's override checks with secrets
// refused and the limit held to plain host patterns, and untrusted extra
// vars may not shadow a secret of the retry's failed hosts (2.139); a
// person's schedule values pass the template's checks as a person's. No
// value of any source may set a field that is secret now. The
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
	// Decision C holds at the retry too (fix round 1 F5): a kept value
	// whose field the template has made secret since the run refuses the
	// retry, whoever set it.
	if name := setsSecretNow(tmpl.ExtraVarsSchema, kept.ExtraVars); name != "" {
		// A value for a secret field is never kept at rest (decision C):
		// the run's kept values end here, not at their time (fix round 2
		// N2).
		if err := r.src.KeptOverrides.EndKeptOverrides(ctx, orgID, jobID); err != nil {
			return nil, fmt.Errorf("end the kept values of a field now secret: %w", err)
		}
		return nil, fmt.Errorf("%w: extra var %s is now a secret field of the template, which a kept value may not set", ErrInvalidInput, name)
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

// setsSecretNow names the first variable (sorted) of vars that holds a
// value for a secret-typed field of sc, at any depth; "" for none.
func setsSecretNow(sc *schema.Schema, vars map[string]any) string {
	if sc == nil || len(vars) == 0 {
		return ""
	}
	var names []string
	_, _ = schema.MapSecrets(sc.Fields, vars, func(path string, v any) (any, error) {
		if parts := strings.FieldsFunc(path, func(r rune) bool { return r == '.' || r == '[' }); len(parts) > 0 {
			names = append(names, parts[0])
		}
		return v, nil
	})
	if len(names) == 0 {
		return ""
	}
	return slices.Min(names)
}
