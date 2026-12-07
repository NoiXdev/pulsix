package notify_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/notify"
)

// The run sources of backlog 2.157: a finished run reaches the union of its
// owner's rules, its template's all-runs rules and the organization's run
// rules, each channel once (ruling R1).

// sameChannels fails unless got queued exactly one delivery for each of
// want, in any order.
func sameChannels(t *testing.T, what string, got []queued, want ...uuid.UUID) {
	t.Helper()
	seen := map[uuid.UUID]int{}
	for _, q := range got {
		seen[q.channel]++
	}
	ok := len(got) == len(want)
	for _, id := range want {
		if seen[id] != 1 {
			ok = false
		}
	}
	if !ok {
		t.Fatalf("%s queued %v, want exactly %v", what, channelsOf(got), want)
	}
}

// finishQueued finishes r and returns what its run.finished queued.
func (w *runOwners) finishQueued(t *testing.T, r jobs.RunGroupResult) []queued {
	t.Helper()
	w.finish(t, r)
	return w.queuedFor(t, r.GroupID)
}

func (w *runOwners) setTemplateRules(t *testing.T, tmpl uuid.UUID, rules []notify.Rule, allRuns []uuid.UUID) {
	t.Helper()
	if _, err := w.svc.SetTemplateRules(db.WithOrgScope(ctx, w.org), w.org, tmpl, rules, allRuns); err != nil {
		t.Fatal(err)
	}
}

func (w *runOwners) setOrgRunRules(t *testing.T, rules []notify.Rule) {
	t.Helper()
	if _, err := w.svc.SetOrgRunRules(db.WithOrgScope(ctx, w.org), w.org, rules); err != nil {
		t.Fatal(err)
	}
}

func failureTo(channels ...uuid.UUID) notify.Rule {
	return notify.Rule{On: notify.CategoryFailure, Channels: channels}
}

// TestUpgradedTemplateRuleStaysManual (ruling R2, R10): a template rule
// written before the scope existed is a manual-runs rule — it reaches the
// template's manual runs and no scheduled or webhook run.
func TestUpgradedTemplateRuleStaysManual(t *testing.T) {
	w := newRunOwners(t, "run-sources-upgraded")
	chE := seedChannel(t, w.d, w.org)
	if _, err := w.d.Pool().Exec(ctx, `INSERT INTO template_notifications (org_id, template_id, channel_id, events) VALUES ($1, $2, $3, '{failure}')`,
		w.org, w.tmpl, chE.ID); err != nil {
		t.Fatal(err)
	}
	sameChannels(t, "scheduled run", w.finishQueued(t, w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, false)), w.chA.ID, w.chB.ID)
	sameChannels(t, "webhook run", w.finishQueued(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, false)), w.chD.ID)
	sameChannels(t, "manual run", w.finishQueued(t, w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)), w.chC.ID, chE.ID)
}

// TestAllRunsTemplateRulesCoverEveryRun (ruling R3): a template's all-runs
// rule reaches the template's runs however they started, on top of the
// schedule's or the trigger's own, and a manual run's channel once.
func TestAllRunsTemplateRulesCoverEveryRun(t *testing.T) {
	w := newRunOwners(t, "run-sources-all-runs")
	w.setTemplateRules(t, w.tmpl, []notify.Rule{failureTo(w.chC.ID), {On: notify.CategorySuccess, Channels: []uuid.UUID{w.chC.ID}}}, []uuid.UUID{w.chC.ID})

	sameChannels(t, "scheduled run", w.finishQueued(t, w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, false)), w.chA.ID, w.chB.ID, w.chC.ID)
	sameChannels(t, "webhook run", w.finishQueued(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, false)), w.chD.ID, w.chC.ID)
	sameChannels(t, "manual run", w.finishQueued(t, w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)), w.chC.ID)
	sameChannels(t, "webhook success", w.finishQueued(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusSucceeded, false)), w.chC.ID)
}

// TestRunSourcesQueueEachChannelOnce (ruling R1): a channel three sources
// name gets one message, and the event keeps the owner's context.
func TestRunSourcesQueueEachChannelOnce(t *testing.T) {
	w := newRunOwners(t, "run-sources-once")
	w.setOrgRunRules(t, []notify.Rule{failureTo(w.chA.ID, w.chC.ID)})
	w.setTemplateRules(t, w.tmpl, []notify.Rule{failureTo(w.chA.ID)}, []uuid.UUID{w.chA.ID})

	got := w.finishQueued(t, w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, false))
	sameChannels(t, "scheduled run", got, w.chA.ID, w.chB.ID, w.chC.ID)
	for _, q := range got {
		if q.ev.Schedule == nil || q.ev.Schedule.ID != w.schedule || q.ev.Schedule.Name != "Nightly" || q.ev.Trigger != nil || q.ev.Run.Trigger != "schedule" {
			t.Fatalf("event for %s = %+v, want the schedule's context", q.channel, q.ev)
		}
	}
}

// TestOrgRunRulesCoverEveryRunWithATemplate (ruling R3): the organization's
// run rules reach every run with a template, however it started, through
// enabled channels only; a run without a template reaches none.
func TestOrgRunRulesCoverEveryRunWithATemplate(t *testing.T) {
	w := newRunOwners(t, "run-sources-org")
	w.setOrgRunRules(t, []notify.Rule{failureTo(w.chD.ID, w.chDisabled.ID)})

	sameChannels(t, "manual run", w.finishQueued(t, w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)), w.chC.ID, w.chD.ID)
	sameChannels(t, "scheduled run", w.finishQueued(t, w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, false)), w.chA.ID, w.chB.ID, w.chD.ID)
	sameChannels(t, "webhook run", w.finishQueued(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, false)), w.chD.ID)
	sameChannels(t, "manual success", w.finishQueued(t, w.run(jobs.TriggerManual, nil, jobs.StatusSucceeded, false)), w.chC.ID)

	noTemplate := w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)
	noTemplate.TemplateID = nil
	if got := w.finishQueued(t, noTemplate); len(got) != 0 {
		t.Fatalf("a run without a template queued %v", channelsOf(got))
	}
}

// TestDryRunTellsNoSource: a dry run notifies nobody, under its owner's,
// its template's all-runs or the organization's rules.
func TestDryRunTellsNoSource(t *testing.T) {
	w := newRunOwners(t, "run-sources-dry")
	w.setOrgRunRules(t, []notify.Rule{failureTo(w.chD.ID)})
	w.setTemplateRules(t, w.tmpl, []notify.Rule{failureTo(w.chC.ID)}, []uuid.UUID{w.chC.ID})

	w.finish(t, w.run(jobs.TriggerManual, nil, jobs.StatusFailed, true))
	w.finish(t, w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, true))
	w.finish(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, true))
	group := uuid.Must(uuid.NewV7())
	_, follow, parent := w.seedFollowUp(t, "restart-services", "webhook", &w.trigger, w.tmpl, &group)
	chained := w.chained(group, parent, follow, jobs.StatusFailed)
	chained.CheckMode = true
	w.finish(t, chained)
	if got := w.queued(t); len(got) != 0 {
		t.Fatalf("dry runs queued %v", channelsOf(got))
	}
}

// TestFollowUpUsesItsOwnTemplatesAllRunsRules (ruling R3): a follow-up
// reaches its chain root's owner and its OWN template's all-runs rules,
// not the root template's.
func TestFollowUpUsesItsOwnTemplatesAllRunsRules(t *testing.T) {
	w := newRunOwners(t, "run-sources-follow-up")
	w.setTemplateRules(t, w.tmpl, []notify.Rule{failureTo(w.chC.ID)}, []uuid.UUID{w.chC.ID})
	group := uuid.Must(uuid.NewV7())
	_, follow, parent := w.seedFollowUp(t, "restart-services", "webhook", &w.trigger, w.tmpl, &group)
	w.setTemplateRules(t, follow, []notify.Rule{failureTo(w.chB.ID)}, []uuid.UUID{w.chB.ID})

	got := w.finishQueued(t, w.chained(group, parent, follow, jobs.StatusFailed))
	sameChannels(t, "follow-up", got, w.chD.ID, w.chB.ID)
	for _, q := range got {
		if ev := q.ev; ev.Template == nil || ev.Template.ID != follow || ev.FollowUpOf == nil || ev.FollowUpOf.Name != "patch-all" ||
			ev.Trigger == nil || ev.Trigger.ID != w.trigger || ev.Run.Trigger != "webhook" {
			t.Fatalf("follow-up event = %+v", ev)
		}
	}
}

// TestOwnerlessRunsReachTemplateAndOrgRules (ruling R4): a run without an
// owner — a follow-up of a chain the system started, a webhook run whose
// trigger is gone — still reaches the organization's rules, named by its
// template and its own trigger kind, without a schedule or trigger ref.
func TestOwnerlessRunsReachTemplateAndOrgRules(t *testing.T) {
	w := newRunOwners(t, "run-sources-ownerless")
	w.setOrgRunRules(t, []notify.Rule{failureTo(w.chD.ID)})

	group := uuid.Must(uuid.NewV7())
	_, follow, parent := w.seedFollowUp(t, "system-follow-up", "system", nil, w.tmpl, &group)
	got := w.finishQueued(t, w.chained(group, parent, follow, jobs.StatusFailed))
	sameChannels(t, "system chain's follow-up", got, w.chD.ID)
	if ev := got[0].ev; ev.Schedule != nil || ev.Trigger != nil || ev.Run.Trigger != jobs.TriggerChain || ev.Template == nil ||
		ev.Template.ID != follow || ev.Template.Name != "system-follow-up" || ev.FollowUpOf == nil || ev.FollowUpOf.Name != "patch-all" ||
		ev.Org.Slug != "run-sources-ownerless" {
		t.Fatalf("system chain's follow-up event = %+v", ev)
	}

	if _, err := w.d.Pool().Exec(ctx, `DELETE FROM job_triggers WHERE id = $1`, w.trigger); err != nil {
		t.Fatal(err)
	}
	got = w.finishQueued(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, false))
	sameChannels(t, "webhook run of a deleted trigger", got, w.chD.ID)
	if ev := got[0].ev; ev.Trigger != nil || ev.Schedule != nil || ev.Run.Trigger != "webhook" || ev.Template == nil || ev.Template.Name != "patch-all" ||
		ev.FollowUpOf != nil {
		t.Fatalf("webhook run of a deleted trigger event = %+v", ev)
	}
}

// TestEveryOwnerlessRunReachesTheOrganizationsRules (ruling R4): each way a
// run of a template ends up without an owner — a webhook run without a
// trigger reference, a follow-up without a parent reference, without a row
// or with an empty path, a scheduled run of a deleted schedule — still
// reaches the organization's rules, without a schedule or trigger ref. A
// run whose template is gone too reaches nobody.
func TestEveryOwnerlessRunReachesTheOrganizationsRules(t *testing.T) {
	w := newRunOwners(t, "run-sources-ownerless-all")
	w.setOrgRunRules(t, []notify.Rule{failureTo(w.chD.ID)})
	ownerless := func(what string, r jobs.RunGroupResult, wantFollowUp bool) {
		t.Helper()
		got := w.finishQueued(t, r)
		sameChannels(t, what, got, w.chD.ID)
		if ev := got[0].ev; ev.Schedule != nil || ev.Trigger != nil || ev.Run.Trigger != r.Trigger || ev.Template == nil ||
			ev.Template.ID != *r.TemplateID || (ev.FollowUpOf != nil) != wantFollowUp {
			t.Fatalf("%s event = %+v", what, ev)
		}
	}

	ownerless("webhook run without a trigger reference", w.run(jobs.TriggerWebhook, nil, jobs.StatusFailed, false), false)

	group := uuid.Must(uuid.NewV7())
	_, follow, _ := w.seedFollowUp(t, "no-parent", "schedule", &w.schedule, w.tmpl, &group)
	noParent := w.chained(group, uuid.Nil, follow, jobs.StatusFailed)
	noParent.TriggerRef = nil
	ownerless("follow-up without a parent reference", noParent, false)

	ownerless("follow-up without a row", w.chained(uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), follow, jobs.StatusFailed), false)

	group = uuid.Must(uuid.NewV7())
	rowID, follow, parent := w.seedFollowUp(t, "no-path", "schedule", &w.schedule, w.tmpl, &group)
	if _, err := w.d.Pool().Exec(ctx, `UPDATE run_follow_ups SET path = '{}' WHERE id = $1`, rowID); err != nil {
		t.Fatal(err)
	}
	ownerless("follow-up with an empty path", w.chained(group, parent, follow, jobs.StatusFailed), false)

	// The root schedule deleted: its follow-up and its scheduled run lose
	// their owner, not the organization's rules.
	group = uuid.Must(uuid.NewV7())
	_, follow, parent = w.seedFollowUp(t, "orphan", "schedule", &w.schedule, w.tmpl, &group)
	if _, err := w.d.Pool().Exec(ctx, `DELETE FROM schedules WHERE id = $1`, w.schedule); err != nil {
		t.Fatal(err)
	}
	ownerless("follow-up of a deleted schedule", w.chained(group, parent, follow, jobs.StatusFailed), true)
	ownerless("scheduled run of a deleted schedule", w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, false), false)

	gone := w.run(jobs.TriggerWebhook, nil, jobs.StatusFailed, false)
	missing := uuid.Must(uuid.NewV7())
	gone.TemplateID = &missing
	if got := w.finishQueued(t, gone); len(got) != 0 {
		t.Fatalf("a run of a deleted template queued %v", channelsOf(got))
	}
}
