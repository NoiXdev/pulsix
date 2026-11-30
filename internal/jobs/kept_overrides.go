// Run overrides kept for a retry (backlog 2.55): a failed or errored run
// whose limit or extra vars a schedule or a webhook set keeps its sealed
// payload for KeptOverridesFor after it ends, so a retry of its failed
// hosts repeats them instead of the template's own values.
package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/inventory/schema"
)

// KeptOverridesFor is how long a failed run keeps its overrides for a
// retry after it ends (backlog 2.55 R4).
const KeptOverridesFor = 7 * 24 * time.Hour

// keepsOverrides reports whether a run of tmpl with ov keeps ov for a
// retry should it fail: a real run that was asked to (KeepForRetry) and
// carries a limit or extra vars, none of which sets a secret-typed field
// of the template (R3: a secret value is never kept at rest past its run).
func keepsOverrides(tmpl TemplateRow, ov *RunOverrides) bool {
	if ov == nil || !ov.KeepForRetry || ov.Check || (ov.Limit == nil && len(ov.ExtraVars) == 0) {
		return false
	}
	return !setsSecret(tmpl.ExtraVarsSchema, ov.ExtraVars)
}

// keptFrom is KeptFrom of possibly nil overrides.
func (o *RunOverrides) keptFrom() *uuid.UUID {
	if o == nil {
		return nil
	}
	return o.KeptFrom
}

// setsSecret reports whether vars hold a value for a secret-typed field of
// the schema, at any depth. A schema that does not parse counts as one:
// nothing is kept that cannot be shown to hold no secret.
func setsSecret(schemaRaw json.RawMessage, vars map[string]any) bool {
	if len(vars) == 0 || isJSONNull(schemaRaw) {
		return false
	}
	var sc schema.Schema
	if err := json.Unmarshal(schemaRaw, &sc); err != nil {
		return true
	}
	found := false
	_, _ = schema.MapSecrets(sc.Fields, vars, func(_ string, v any) (any, error) {
		found = true
		return v, nil
	})
	return found
}

// KeptOverrides opens the overrides a failed run of the organization kept
// for its retry (backlog 2.55): its limit, extra vars and untrusted marks
// with their source, marked KeepForRetry so the retry keeps them again;
// nil when the job kept none or their time has passed, whether or not the
// reaper wiped them yet. They are opened in manager memory only, to be
// checked again and sealed into the retry's own payload; nothing returns
// them to a caller outside the manager.
func (s *Service) KeptOverrides(ctx context.Context, orgID, jobID uuid.UUID) (*RunOverrides, error) {
	j, err := s.store.GetJob(ctx, orgID, jobID)
	if err != nil {
		return nil, err
	}
	if j.Kind != KindRun || j.OverridesKeptUntil == nil || !s.now().Before(*j.OverridesKeptUntil) || len(j.Payload) == 0 {
		return nil, nil
	}
	// A deleted schedule or trigger ends what its runs kept here and now,
	// not only at the reaper's next sweep (fix round 2 N1).
	if j.OverridesSourceRef != nil {
		gone, err := s.store.EndOrphanedKeptOverrides(ctx, orgID, jobID)
		if err != nil {
			return nil, err
		}
		if gone {
			return nil, nil
		}
	}
	plain, err := openSealedPayload(s.box, j)
	if err != nil {
		return nil, err
	}
	var ov RunOverrides
	dec := json.NewDecoder(strings.NewReader(plain))
	dec.UseNumber()
	if err := dec.Decode(&ov); err != nil {
		return nil, fmt.Errorf("decode kept overrides: %w", err)
	}
	out := &RunOverrides{Limit: ov.Limit, ExtraVars: ov.ExtraVars, Untrusted: ov.Untrusted,
		UntrustedVars: ov.UntrustedVars, UntrustedLimit: ov.UntrustedLimit, KeepForRetry: true,
		KeptUntil: j.OverridesKeptUntil, KeptFrom: cmp.Or(j.OverridesSourceRef, j.TriggerRef)}
	if out.varsUntrusted() || out.limitUntrusted() {
		// The retry is a manual run: the source decides how the claim
		// judges the values, so one the payload lacks comes from the
		// trigger of the run that took them (untrustedOrigin).
		out.UntrustedSource = ov.untrustedOrigin(j.Trigger)
	}
	return out, nil
}

// EndKeptOverrides ends what a failed run kept for its retry (fix round 2
// N2): a value the retry may no longer repeat is not kept either.
func (s *Service) EndKeptOverrides(ctx context.Context, orgID, jobID uuid.UUID) error {
	return s.store.EndKeptOverrides(ctx, orgID, jobID)
}

// keptOrphaned is the condition a kept payload's schedule or trigger is
// gone under (SweepKeptOverrides, EndOrphanedKeptOverrides).
const keptOrphaned = `overrides_source_ref IS NOT NULL
	AND NOT EXISTS (SELECT 1 FROM schedules s WHERE s.id = jobs.overrides_source_ref)
	AND NOT EXISTS (SELECT 1 FROM job_triggers t WHERE t.id = jobs.overrides_source_ref)`

// EndKeptOverrides implements Store.
func (s *SQLStore) EndKeptOverrides(ctx context.Context, orgID, id uuid.UUID) error {
	if _, err := s.d.Exec(ctx,
		`UPDATE jobs SET payload = NULL, overrides_kept_until = LEAST(overrides_kept_until, now())
		 WHERE org_id = $1 AND id = $2 AND overrides_kept_until IS NOT NULL`, orgID, id); err != nil {
		return fmt.Errorf("end kept run overrides: %w", err)
	}
	return nil
}

// EndOrphanedKeptOverrides implements Store.
func (s *SQLStore) EndOrphanedKeptOverrides(ctx context.Context, orgID, id uuid.UUID) (bool, error) {
	tag, err := s.d.Exec(ctx,
		`UPDATE jobs SET payload = NULL, overrides_kept_until = LEAST(overrides_kept_until, now())
		 WHERE org_id = $1 AND id = $2 AND overrides_kept_until IS NOT NULL AND payload IS NOT NULL AND `+keptOrphaned, orgID, id)
	if err != nil {
		return false, fmt.Errorf("end kept run overrides of a deleted source: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// SweepKeptOverrides wipes every kept run payload whose time has passed
// (backlog 2.55 R1), and every one whose schedule or webhook trigger has
// been deleted since (fix round 1 F8), ending its kept time then; it
// reports how many it wiped. overrides_kept_until stays as the record of
// what was kept: a time in the past means the values are gone. The reaper
// runs it on every pass, org-unscoped like its other scans.
func (q *SQLQueue) SweepKeptOverrides(ctx context.Context) (int64, error) {
	now := q.now()
	expired, err := q.db.Pool().Exec(ctx,
		`UPDATE jobs SET payload = NULL
		 WHERE overrides_kept_until IS NOT NULL AND payload IS NOT NULL AND overrides_kept_until <= $1`,
		now)
	if err != nil {
		return 0, fmt.Errorf("wipe expired kept run overrides: %w", err)
	}
	orphaned, err := q.db.Pool().Exec(ctx,
		`UPDATE jobs SET payload = NULL, overrides_kept_until = LEAST(overrides_kept_until, $1)
		 WHERE overrides_kept_until IS NOT NULL AND payload IS NOT NULL AND `+keptOrphaned,
		now)
	if err != nil {
		return 0, fmt.Errorf("wipe kept run overrides of a deleted schedule or trigger: %w", err)
	}
	return expired.RowsAffected() + orphaned.RowsAffected(), nil
}
