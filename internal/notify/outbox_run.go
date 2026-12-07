package notify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/jobs"
)

// The run.finished side of the outbox: which rule set a finished run group
// is reported under, and the event it is reported as.

// eventContext holds the names an event carries, read when it is enqueued.
// ParentTemplateName is empty for an event that is not a follow-up's;
// ScheduleName and TriggerName are set for their owner only.
type eventContext struct {
	OrgSlug, OrgName, ScheduleName, TriggerName string
	TemplateID                                  uuid.UUID
	TemplateName                                string
	ParentTemplateName                          string
}

// ownerKind names what a rule set hangs off.
type ownerKind string

const (
	ownerSchedule ownerKind = jobs.TriggerSchedule
	ownerTrigger  ownerKind = jobs.TriggerWebhook
	ownerTemplate ownerKind = jobs.TriggerManual
)

// ruleOwner is the rule set that owns a finished run (backlog 2.72, ruling
// R1): the schedule of a scheduled run, the trigger of a webhook run, the
// template of a manual run — for a follow-up, its chain root's. Its kind is
// also the run's run.trigger. Since backlog 2.157 it is one of the run's
// three sources (outbox_run_sources.go).
type ruleOwner struct {
	kind ownerKind
	id   uuid.UUID
}

// RunGroupFinished implements jobs.RunGroupSink: a run group that finished
// is reported to the union of three sources' channels for the run's
// categories (backlog 2.157, ruling R1) — its owner's rules (a schedule's,
// a webhook trigger's or, for a manual run (a retry too), its template's),
// its template's all-runs rules and the organization's run rules. ctx
// carries the finishing transaction. A dry run (check mode) changed nothing
// and notifies nobody, under any source; a run with neither an owner nor a
// template has no source.
func (o *Outbox) RunGroupFinished(ctx context.Context, r jobs.RunGroupResult) error {
	if r.CheckMode {
		return nil
	}
	if r.Trigger == jobs.TriggerChain {
		return o.chainedRunFinished(ctx, r)
	}
	var owner *ruleOwner
	if found, ok := runOwner(r); ok {
		owner = &found
	} else if r.TemplateID == nil {
		return nil
	}
	sp, err := o.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin notification savepoint: %w", err)
	}
	return o.inSavepoint(ctx, sp, func(q *gen.Queries) error {
		return o.queueRunFinished(ctx, q, r, owner, nil)
	})
}

// runOwner picks the owner of a run that is not a follow-up: a scheduled
// or webhook run by its trigger reference, a manual run of a template by
// that template. Anything else (a system job, a manual group without a
// template, a webhook repository sync) has none.
func runOwner(r jobs.RunGroupResult) (ruleOwner, bool) {
	switch r.Trigger {
	case jobs.TriggerSchedule:
		if r.TriggerRef != nil {
			return ruleOwner{ownerSchedule, *r.TriggerRef}, true
		}
	case jobs.TriggerWebhook:
		if r.TriggerRef != nil && r.TemplateID != nil {
			return ruleOwner{ownerTrigger, *r.TriggerRef}, true
		}
	case jobs.TriggerManual:
		if r.TemplateID != nil {
			return ruleOwner{ownerTemplate, *r.TemplateID}, true
		}
	}
	return ruleOwner{}, false
}

// chainedRunFinished reports a follow-up's run group with its chain root's
// owner: the root schedule, the root webhook trigger or, for a chain started
// by hand, the root template (the chain's first path entry). A follow-up
// without one — of a chain the system started, or whose row is missing —
// still reaches its template's all-runs and the organization's run rules
// (ruling R4). The row is found by the run's parent group (its trigger_ref)
// and template, never by child_group_id, which the starter may not have
// committed yet when a quick child run finishes.
func (o *Outbox) chainedRunFinished(ctx context.Context, r jobs.RunGroupResult) error {
	if r.TemplateID == nil {
		return nil
	}
	sp, err := o.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin notification savepoint: %w", err)
	}
	return o.inSavepoint(ctx, sp, func(q *gen.Queries) error {
		if r.TriggerRef == nil {
			return o.queueRunFinished(ctx, q, r, nil, nil)
		}
		row, err := q.GetFollowUpOfChainedRun(ctx, gen.GetFollowUpOfChainedRunParams{OrgID: r.OrgID, ParentGroupID: *r.TriggerRef, TemplateID: *r.TemplateID})
		if errors.Is(err, pgx.ErrNoRows) {
			return o.queueRunFinished(ctx, q, r, nil, nil)
		}
		if err != nil {
			return fmt.Errorf("read follow-up of run group: %w", err)
		}
		owner, fu := chainOwner(row)
		return o.queueRunFinished(ctx, q, r, owner, fu)
	})
}

// chainOwner is the owner of a follow-up's row (nil for a chain the system
// started or a row without a path) and, when the row has a path, its
// templates.
func chainOwner(row gen.GetFollowUpOfChainedRunRow) (*ruleOwner, *followUpRef) {
	if len(row.Path) == 0 {
		return nil, nil
	}
	fu := &followUpRef{template: row.TemplateID, parent: row.Path[len(row.Path)-1]}
	switch {
	case row.RootTrigger == jobs.TriggerSchedule && row.RootRef.Valid:
		return &ruleOwner{ownerSchedule, uuid.UUID(row.RootRef.Bytes)}, fu
	case row.RootTrigger == jobs.TriggerWebhook && row.RootRef.Valid:
		return &ruleOwner{ownerTrigger, uuid.UUID(row.RootRef.Bytes)}, fu
	case row.RootTrigger == jobs.TriggerManual:
		return &ruleOwner{ownerTemplate, row.Path[0]}, fu
	}
	return nil, fu
}

// followUpRef names the templates of a chained run.
type followUpRef struct{ template, parent uuid.UUID }

// queueRunFinished queues the run.finished event of r for the union of its
// sources' channels; owner is nil when the run has none, fu is set for a
// chained run whose row has a path.
func (o *Outbox) queueRunFinished(ctx context.Context, q *gen.Queries, r jobs.RunGroupResult, owner *ruleOwner, fu *followUpRef) error {
	result := "succeeded"
	switch r.Status {
	case jobs.StatusFailed, jobs.StatusError:
		result = "failed"
	case jobs.StatusCancelled:
		result = "cancelled"
	}
	cats := runCategories(result, r.HostsChanged)
	channels, err := o.runChannels(ctx, q, r.OrgID, owner, r.TemplateID, categoryNames(cats))
	if err != nil {
		return fmt.Errorf("read notification rules: %w", err)
	}
	if len(channels) == 0 {
		return nil
	}
	var runTemplate uuid.UUID
	if r.TemplateID != nil {
		runTemplate = *r.TemplateID
	}
	sc, owner, err := o.runContext(ctx, q, r.OrgID, owner, runTemplate, fu)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read notification context: %w", err)
	}
	return o.insert(ctx, q, r.OrgID, "run:"+r.GroupID.String(), o.runEvent(r, result, cats, sc, owner, fu), channels)
}

// runEvent is the run.finished event of r. With an owner, run.trigger is
// the owner's kind and a schedule or trigger owner is named; without one
// it is the run's own trigger kind and neither is (ruling R4).
func (o *Outbox) runEvent(r jobs.RunGroupResult, result string, cats []Category, sc eventContext, owner *ruleOwner, fu *followUpRef) Event {
	trigger := r.Trigger
	if owner != nil {
		trigger = string(owner.kind)
	}
	run := &RunSummary{
		ID: r.FirstJobID, Result: result, Trigger: trigger, Hosts: r.Hosts, HostsOK: r.HostsOK(), HostsChanged: r.HostsChanged,
		HostsFailed: r.HostsFailed, HostsNoResult: r.HostsNoResult, HostsExcluded: r.HostsExcluded,
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
	if r.StartedAt != nil && r.FinishedAt != nil {
		run.DurationSeconds = int64(r.FinishedAt.Sub(*r.StartedAt).Round(time.Second) / time.Second)
	}
	at := o.now()
	if r.FinishedAt != nil {
		at = *r.FinishedAt
	}
	ev := Event{
		Kind: EventRunFinished, At: at, Org: OrgRef{ID: r.OrgID, Slug: sc.OrgSlug, Name: sc.OrgName}, Categories: cats,
		Template:   &NamedRef{ID: sc.TemplateID, Name: sc.TemplateName},
		FollowUpOf: sc.followUpOf(fu),
		Run:        run, URL: o.publicURL + "/o/" + sc.OrgSlug + "/runs/" + r.FirstJobID.String(),
	}
	if owner != nil {
		switch owner.kind {
		case ownerSchedule:
			ev.Schedule = &NamedRef{ID: owner.id, Name: sc.ScheduleName}
		case ownerTrigger:
			ev.Trigger = &NamedRef{ID: owner.id, Name: sc.TriggerName}
		}
	}
	return ev
}

// enqueueOwned queues ev for every enabled channel the owner's rules route
// any of cats to. An owner deleted meanwhile (its rules go with it)
// enqueues nothing. runTemplate is the run's template, which a trigger's or
// a template's message names; a schedule's names the schedule's own
// template. fu is set for a chain's follow-up: the names then come from
// the follow-up and parent templates.
func (o *Outbox) enqueueOwned(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner ruleOwner, runTemplate uuid.UUID, key string, cats []Category, fu *followUpRef,
	build func(sc eventContext, cats []Category) Event) error {
	channels, err := o.ruleChannels(ctx, q, orgID, owner, categoryNames(cats))
	if err != nil {
		return fmt.Errorf("read notification rules: %w", err)
	}
	if len(channels) == 0 {
		return nil
	}
	sc, err := o.loadContext(ctx, q, orgID, owner, runTemplate, fu)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read notification context: %w", err)
	}
	return o.insert(ctx, q, orgID, key, build(sc, cats), channels)
}

// ruleChannels reads the enabled channels owner's rules route any of the
// categories to.
func (o *Outbox) ruleChannels(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner ruleOwner, categories []string) ([]uuid.UUID, error) {
	switch owner.kind {
	case ownerTrigger:
		return q.NotifyTriggerRuleChannels(ctx, gen.NotifyTriggerRuleChannelsParams{OrgID: orgID, TriggerID: owner.id, Categories: categories})
	case ownerTemplate:
		return q.NotifyTemplateRuleChannels(ctx, gen.NotifyTemplateRuleChannelsParams{OrgID: orgID, TemplateID: owner.id, Categories: categories})
	}
	return q.NotifyRuleChannels(ctx, gen.NotifyRuleChannelsParams{OrgID: orgID, ScheduleID: owner.id, Categories: categories})
}

// loadContext reads the names an event carries; pgx.ErrNoRows when the
// owner is gone.
func (o *Outbox) loadContext(ctx context.Context, q *gen.Queries, orgID uuid.UUID, owner ruleOwner, runTemplate uuid.UUID, fu *followUpRef) (eventContext, error) {
	tmpl, parent := runTemplate, uuid.Nil
	if fu != nil {
		tmpl, parent = fu.template, fu.parent
	}
	switch owner.kind {
	case ownerTrigger:
		sc, err := q.NotifyTriggerContext(ctx, gen.NotifyTriggerContextParams{OrgID: orgID, TriggerID: owner.id, TemplateID: tmpl, ParentTemplateID: parent})
		return eventContext{OrgSlug: sc.OrgSlug, OrgName: sc.OrgName, TriggerName: sc.TriggerName, TemplateID: tmpl, TemplateName: sc.TemplateName, ParentTemplateName: sc.ParentTemplateName}, err
	case ownerTemplate:
		sc, err := q.NotifyTemplateContext(ctx, gen.NotifyTemplateContextParams{OrgID: orgID, OwnerTemplateID: owner.id, TemplateID: tmpl, ParentTemplateID: parent})
		return eventContext{OrgSlug: sc.OrgSlug, OrgName: sc.OrgName, TemplateID: tmpl, TemplateName: sc.TemplateName, ParentTemplateName: sc.ParentTemplateName}, err
	}
	if fu == nil {
		sc, err := q.NotifyScheduleContext(ctx, gen.NotifyScheduleContextParams{OrgID: orgID, ScheduleID: owner.id})
		return eventContext{OrgSlug: sc.OrgSlug, OrgName: sc.OrgName, ScheduleName: sc.ScheduleName, TemplateID: sc.TemplateID, TemplateName: sc.TemplateName}, err
	}
	sc, err := q.NotifyFollowUpContext(ctx, gen.NotifyFollowUpContextParams{OrgID: orgID, ScheduleID: owner.id, TemplateID: fu.template, ParentTemplateID: fu.parent})
	return eventContext{OrgSlug: sc.OrgSlug, OrgName: sc.OrgName, ScheduleName: sc.ScheduleName, TemplateID: fu.template, TemplateName: sc.TemplateName, ParentTemplateName: sc.ParentTemplateName}, err
}

// followUpOf is the event's FollowUpOf for fu: nil for a plain run.
func (c eventContext) followUpOf(fu *followUpRef) *NamedRef {
	if fu == nil {
		return nil
	}
	return &NamedRef{ID: fu.parent, Name: c.ParentTemplateName}
}
