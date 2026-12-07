package notify

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// The sources a finished run is reported to (backlog 2.157, ruling R1):
// its owner's rules, its template's all-runs rules and the organization's
// run rules, joined into one set of channels that the one event is queued
// for.

// unionChannels joins the sources' channels in order, each channel once,
// where it is first seen.
func unionChannels(sets ...[]uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, set := range sets {
		for _, id := range set {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// runChannels reads the enabled channels a finished run is reported to for
// any of the categories: owner's rules (none when owner is nil), then, for a
// run of a template, that template's all-runs rules (a follow-up's own
// template, ruling R3) and the organization's run rules.
func (o *Outbox) runChannels(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner *ruleOwner, runTemplate *uuid.UUID, categories []string) ([]uuid.UUID, error) {
	var owned, allRuns, org []uuid.UUID
	var err error
	if owner != nil {
		if owned, err = o.ruleChannels(ctx, q, orgID, *owner, categories); err != nil {
			return nil, fmt.Errorf("owner's rules: %w", err)
		}
	}
	if runTemplate != nil {
		allRuns, err = q.NotifyTemplateAllRunsRuleChannels(ctx, gen.NotifyTemplateAllRunsRuleChannelsParams{OrgID: orgID, TemplateID: *runTemplate, Categories: categories})
		if err != nil {
			return nil, fmt.Errorf("template's all-runs rules: %w", err)
		}
		if org, err = q.NotifyOrgRunRuleChannels(ctx, gen.NotifyOrgRunRuleChannelsParams{OrgID: orgID, Categories: categories}); err != nil {
			return nil, fmt.Errorf("organization's run rules: %w", err)
		}
	}
	return unionChannels(owned, allRuns, org), nil
}

// runContext reads the names a finished run's event carries and returns the
// owner they were read through. Without an owner, or with one deleted
// meanwhile, the names come through the run's own template and the owner
// returned is nil (ruling R4); pgx.ErrNoRows when that template is gone
// too.
func (o *Outbox) runContext(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner *ruleOwner, runTemplate uuid.UUID, fu *followUpRef) (eventContext, *ruleOwner, error) {
	if owner != nil {
		sc, err := o.loadContext(ctx, q, orgID, *owner, runTemplate, fu)
		if !errors.Is(err, pgx.ErrNoRows) {
			return sc, owner, err
		}
	}
	sc, err := o.loadContext(ctx, q, orgID, ruleOwner{ownerTemplate, runTemplate}, runTemplate, fu)
	return sc, nil, err
}

// categoryNames is cats as the rule queries take them.
func categoryNames(cats []Category) []string {
	names := make([]string, len(cats))
	for i, c := range cats {
		names[i] = string(c)
	}
	return names
}
