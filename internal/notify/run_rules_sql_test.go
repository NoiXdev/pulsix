package notify_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/notify"
)

// seedTrigger inserts a template-run webhook trigger for the world's
// schedule template.
func (w *outboxWorld) seedTrigger(t *testing.T, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := w.d.Pool().Exec(ctx, `INSERT INTO job_triggers (id, org_id, kind, template_id, name, preset, auth, signature_header, secret, rate_limit)
		VALUES ($1, $2, 'template_run', $3, $4, 'pulsix', 'hmac', 'X-Signature', '\x04', '{}')`, id, w.org, w.rootTemplate(t), name); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestTriggerAndTemplateRulesRoundTrip (backlog 2.72): a trigger's and a
// template's rules are stored merged per channel and read back per
// category; an unknown channel is invalid input and an empty set clears.
func TestTriggerAndTemplateRulesRoundTrip(t *testing.T) {
	w := newOutboxWorld(t, "run-rules-roundtrip")
	scoped := db.WithOrgScope(ctx, w.org)
	trigger, tmpl := w.seedTrigger(t, "deploy hook"), w.rootTemplate(t)
	rules := []notify.Rule{
		{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID, w.chB.ID}},
		{On: notify.CategorySuccess, Channels: []uuid.UUID{w.chB.ID}},
	}
	views, err := w.svc.SetTriggerRules(scoped, w.org, trigger, rules)
	if err != nil || len(views) != 2 || views[0].On != notify.CategoryFailure || len(views[0].Channels) != 2 || views[1].On != notify.CategorySuccess {
		t.Fatalf("trigger rules = %+v, %v", views, err)
	}
	if set, err := w.svc.SetTemplateRules(scoped, w.org, tmpl, rules[1:], nil); err != nil || len(set.Rules) != 1 || set.Rules[0].Channels[0].ID != w.chB.ID {
		t.Fatalf("template rules = %+v, %v", set, err)
	}
	// The two owners do not see each other's rules, nor the schedule's.
	if set, err := w.svc.TemplateRules(scoped, w.org, tmpl); err != nil || len(set.Rules) != 1 {
		t.Fatalf("template read = %+v, %v", set, err)
	}
	unknown := []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{uuid.Must(uuid.NewV7())}}}
	if _, err := w.svc.SetTriggerRules(scoped, w.org, trigger, unknown); !errors.Is(err, notify.ErrInvalidInput) {
		t.Fatalf("trigger unknown channel = %v", err)
	}
	if _, err := w.svc.SetTemplateRules(scoped, w.org, tmpl, unknown, nil); !errors.Is(err, notify.ErrInvalidInput) {
		t.Fatalf("template unknown channel = %v", err)
	}
	if views, err := w.svc.SetTriggerRules(scoped, w.org, trigger, nil); err != nil || len(views) != 0 {
		t.Fatalf("clearing = %+v, %v", views, err)
	}
}

// TestReplaceRulesOnADeletedOwner: a trigger or template deleted between
// the handler's read and the write is a missing owner, not the unknown
// channel the other foreign key reports.
func TestReplaceRulesOnADeletedOwner(t *testing.T) {
	w := newOutboxWorld(t, "run-rules-gone")
	scoped := db.WithOrgScope(ctx, w.org)
	rule := []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID}}}
	if _, err := w.svc.SetTriggerRules(scoped, w.org, uuid.Must(uuid.NewV7()), rule); !errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("a missing trigger = %v, want ErrNotFound", err)
	}
	if _, err := w.svc.SetTemplateRules(scoped, w.org, uuid.Must(uuid.NewV7()), rule, nil); !errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("a missing template = %v, want ErrNotFound", err)
	}
}

// runOwners extends the outbox world (schedule rules: failure → A and B,
// change → B) with a trigger and two more channels: the template's rules
// send failure and success to C (and failure to the disabled channel), the
// trigger's send failure to D.
type runOwners struct {
	*outboxWorld
	trigger, tmpl uuid.UUID
	chC, chD      notify.Channel
}

func newRunOwners(t *testing.T, slug string) *runOwners {
	t.Helper()
	w := &runOwners{outboxWorld: newOutboxWorld(t, slug)}
	w.trigger, w.tmpl = w.seedTrigger(t, "deploy hook"), w.rootTemplate(t)
	w.chC, w.chD = seedChannel(t, w.d, w.org), seedChannel(t, w.d, w.org)
	scoped := db.WithOrgScope(ctx, w.org)
	if _, err := w.svc.SetTemplateRules(scoped, w.org, w.tmpl, []notify.Rule{
		{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chC.ID, w.chDisabled.ID}},
		{On: notify.CategorySuccess, Channels: []uuid.UUID{w.chC.ID}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SetTriggerRules(scoped, w.org, w.trigger, []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chD.ID}}}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *runOwners) run(trigger string, ref *uuid.UUID, status jobs.Status, check bool) jobs.RunGroupResult {
	first := uuid.Must(uuid.NewV7())
	return jobs.RunGroupResult{
		OrgID: w.org, GroupID: uuid.Must(uuid.NewV7()), FirstJobID: first, TemplateID: &w.tmpl, Trigger: trigger, TriggerRef: ref,
		Status: status, Jobs: 1, Hosts: 2, HostsFailed: 1, CheckMode: check,
	}
}

func channelsOf(got []queued) []uuid.UUID {
	out := make([]uuid.UUID, len(got))
	for i, q := range got {
		out[i] = q.channel
	}
	return out
}

// queuedFor is what group's run.finished queued. Deliveries share the
// fixed clock's created_at, so the world's queued() order is by channel,
// not by insertion; selecting by event key keeps each run's own.
func (w *runOwners) queuedFor(t *testing.T, group uuid.UUID) []queued {
	t.Helper()
	var out []queued
	for _, q := range w.queued(t) {
		if q.key == "run:"+group.String() {
			out = append(out, q)
		}
	}
	return out
}

// TestRunGroupFinishedPicksOneOwner (backlog 2.72, ruling R1): a run is
// reported under exactly one rule set, chosen by how it started — a manual
// run (a retry too) under its template's, a webhook run under its
// trigger's, a scheduled run under its schedule's — never two at once.
func TestRunGroupFinishedPicksOneOwner(t *testing.T) {
	w := newRunOwners(t, "run-owners")

	manual := w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)
	w.finish(t, manual)
	w.finish(t, manual) // a retried finish queues nothing new
	got := w.queuedFor(t, manual.GroupID)
	if len(got) != 1 || got[0].channel != w.chC.ID {
		t.Fatalf("manual run queued %v, want C once", channelsOf(got))
	}
	ev := got[0].ev
	if ev.Kind != notify.EventRunFinished || ev.Schedule != nil || ev.Trigger != nil || ev.Template == nil || ev.Template.Name != "patch-all" ||
		ev.Run == nil || ev.Run.Trigger != "manual" || ev.URL != "https://pulsix.example.test/o/run-owners/runs/"+manual.FirstJobID.String() {
		t.Fatalf("manual event = %+v", ev)
	}

	hook := w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, false)
	w.finish(t, hook)
	got = w.queuedFor(t, hook.GroupID)
	if len(got) != 1 || got[0].channel != w.chD.ID {
		t.Fatalf("webhook run queued %v, want D only", channelsOf(got))
	}
	if ev := got[0].ev; ev.Trigger == nil || ev.Trigger.ID != w.trigger || ev.Trigger.Name != "deploy hook" || ev.Schedule != nil ||
		ev.Template.Name != "patch-all" || ev.Run.Trigger != "webhook" {
		t.Fatalf("webhook event = %+v", ev)
	}

	sched := w.run(jobs.TriggerSchedule, &w.schedule, jobs.StatusFailed, false)
	w.finish(t, sched)
	got = w.queuedFor(t, sched.GroupID)
	if len(got) != 2 {
		t.Fatalf("scheduled run queued %v, want A and B only", channelsOf(got))
	}
	for _, q := range got {
		if q.channel != w.chA.ID && q.channel != w.chB.ID {
			t.Fatalf("scheduled run queued %v, want A and B only", channelsOf(got))
		}
	}
	if ev := got[0].ev; ev.Schedule == nil || ev.Trigger != nil || ev.Run.Trigger != "schedule" {
		t.Fatalf("scheduled event = %+v", ev)
	}

	// A success reaches the template's success channel; a webhook success
	// reaches nobody (the trigger listens to failures only).
	ok := w.run(jobs.TriggerManual, nil, jobs.StatusSucceeded, false)
	w.finish(t, ok)
	if got := w.queuedFor(t, ok.GroupID); len(got) != 1 || got[0].channel != w.chC.ID || got[0].ev.Run.Result != "succeeded" {
		t.Fatalf("manual success queued %v, want C", channelsOf(got))
	}
	before := len(w.queued(t))
	w.finish(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusSucceeded, false))
	// A manual group without a template (a connection test) and a webhook
	// group without a trigger reference queue nothing.
	noTemplate := w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)
	noTemplate.TemplateID = nil
	w.finish(t, noTemplate)
	w.finish(t, w.run(jobs.TriggerWebhook, nil, jobs.StatusFailed, false))
	if after := len(w.queued(t)); after != before {
		t.Fatalf("queued %d more, want none", after-before)
	}
}

// TestRunGroupFinishedIgnoresDryRunsOfEveryOwner (R3): a dry run notifies
// nobody under a template's or a trigger's rules either.
func TestRunGroupFinishedIgnoresDryRunsOfEveryOwner(t *testing.T) {
	w := newRunOwners(t, "run-owners-dry")
	w.finish(t, w.run(jobs.TriggerManual, nil, jobs.StatusFailed, true))
	w.finish(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, true))
	if got := w.queued(t); len(got) != 0 {
		t.Fatalf("dry runs queued %v", channelsOf(got))
	}
}

// TestOutboxNotifiesChainedRunUnderRootTriggerAndTemplate (R5): a
// follow-up reports under its chain root's owner — the trigger of a
// webhook root, the root template of a manual one.
func TestOutboxNotifiesChainedRunUnderRootTriggerAndTemplate(t *testing.T) {
	w := newRunOwners(t, "run-owners-chain")
	hookGroup, manualGroup := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	_, hookFollow, hookParent := w.seedFollowUp(t, "restart-services", "webhook", &w.trigger, w.tmpl, &hookGroup)
	_, manualFollow, manualParent := w.seedFollowUp(t, "smoke-test", "manual", nil, w.tmpl, &manualGroup)

	w.finish(t, w.chained(hookGroup, hookParent, hookFollow, jobs.StatusFailed))
	got := w.queuedFor(t, hookGroup)
	if len(got) != 1 || got[0].channel != w.chD.ID {
		t.Fatalf("webhook chain queued %v, want D", channelsOf(got))
	}
	if ev := got[0].ev; ev.Trigger == nil || ev.Trigger.Name != "deploy hook" || ev.Template.ID != hookFollow || ev.Template.Name != "restart-services" ||
		ev.FollowUpOf == nil || ev.FollowUpOf.Name != "patch-all" || ev.Run.Trigger != "webhook" || ev.Schedule != nil {
		t.Fatalf("webhook chain event = %+v", ev)
	}

	w.finish(t, w.chained(manualGroup, manualParent, manualFollow, jobs.StatusFailed))
	got = w.queuedFor(t, manualGroup)
	if len(got) != 1 || got[0].channel != w.chC.ID {
		t.Fatalf("manual chain queued %v, want C", channelsOf(got))
	}
	if ev := got[0].ev; ev.Trigger != nil || ev.Template.Name != "smoke-test" || ev.FollowUpOf == nil || ev.FollowUpOf.Name != "patch-all" || ev.Run.Trigger != "manual" {
		t.Fatalf("manual chain event = %+v", ev)
	}

	// The root trigger deleted (its rules go with it): nothing.
	if _, err := w.d.Pool().Exec(ctx, `DELETE FROM job_triggers WHERE id = $1`, w.trigger); err != nil {
		t.Fatal(err)
	}
	group := uuid.Must(uuid.NewV7())
	_, follow, parent := w.seedFollowUp(t, "late", "webhook", &w.trigger, w.tmpl, &group)
	w.finish(t, w.chained(group, parent, follow, jobs.StatusFailed))
	w.finish(t, w.run(jobs.TriggerWebhook, &w.trigger, jobs.StatusFailed, false))
	if got := w.queued(t); len(got) != 2 {
		t.Fatalf("a deleted trigger queued %d more", len(got)-2)
	}
}

// TestRetryFollowUpsKeepTheOriginalChainsRules (fix round 1, finding 1):
// a retry is a manual run and reports under its template's rules, but the
// follow-ups it copies keep the original chain's root — here the webhook
// trigger — exactly as a retry of a scheduled run's follow-ups keeps the
// schedule's. So the retry goes to C (template) and its follow-up to D
// (trigger), never both to one owner.
func TestRetryFollowUpsKeepTheOriginalChainsRules(t *testing.T) {
	w := newRunOwners(t, "run-owners-retry")
	retry := w.run(jobs.TriggerManual, nil, jobs.StatusSucceeded, false)
	w.finish(t, retry)
	if got := w.queuedFor(t, retry.GroupID); len(got) != 1 || got[0].channel != w.chC.ID || got[0].ev.Run.Trigger != "manual" {
		t.Fatalf("retry queued %v, want C under the template", channelsOf(got))
	}
	// The row RetryFailedInto copies from the original webhook run: root
	// webhook/T, parent group the retry's own group.
	child := uuid.Must(uuid.NewV7())
	rowID, follow, _ := w.seedFollowUp(t, "restart-services", "webhook", &w.trigger, w.tmpl, &child)
	if _, err := w.d.Pool().Exec(ctx, `UPDATE run_follow_ups SET parent_group_id = $1 WHERE id = $2`, retry.GroupID, rowID); err != nil {
		t.Fatal(err)
	}
	w.finish(t, w.chained(child, retry.GroupID, follow, jobs.StatusFailed))
	got := w.queuedFor(t, child)
	if len(got) != 1 || got[0].channel != w.chD.ID {
		t.Fatalf("the retry's follow-up queued %v, want D under the original trigger", channelsOf(got))
	}
	if ev := got[0].ev; ev.Trigger == nil || ev.Trigger.ID != w.trigger || ev.Run.Trigger != "webhook" {
		t.Fatalf("the retry's follow-up event = %+v", ev)
	}
}

// TestDeepManualChainUsesTheRootTemplate (fix round 1, finding 2): a
// depth-2 follow-up of a manual chain reports under the ROOT template's
// rules (path[0]), not the parent's (path[len-1]), though the event names
// the parent as follow_up_of.
func TestDeepManualChainUsesTheRootTemplate(t *testing.T) {
	w := newRunOwners(t, "run-owners-deep")
	// The middle template (the parent of the follow-up) has its own rules:
	// failure → D.
	child := uuid.Must(uuid.NewV7())
	_, mid, _ := w.seedFollowUp(t, "mid", "manual", nil, w.tmpl, nil)
	if _, err := w.svc.SetTemplateRules(db.WithOrgScope(ctx, w.org), w.org, mid, []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chD.ID}}}, nil); err != nil {
		t.Fatal(err)
	}
	rowID, leaf, parentGroup := w.seedFollowUp(t, "leaf", "manual", nil, mid, &child)
	if _, err := w.d.Pool().Exec(ctx, `UPDATE run_follow_ups SET depth = 2, path = ARRAY[$1, $2]::uuid[] WHERE id = $3`, w.tmpl, mid, rowID); err != nil {
		t.Fatal(err)
	}
	w.finish(t, w.chained(child, parentGroup, leaf, jobs.StatusFailed))
	got := w.queuedFor(t, child)
	if len(got) != 1 || got[0].channel != w.chC.ID {
		t.Fatalf("depth-2 follow-up queued %v, want C (the root template's), not D (the parent's)", channelsOf(got))
	}
	if ev := got[0].ev; ev.Template.Name != "leaf" || ev.FollowUpOf == nil || ev.FollowUpOf.ID != mid || ev.FollowUpOf.Name != "mid" {
		t.Fatalf("depth-2 event = %+v", ev)
	}
}

// TestSharedTemplateRulesStayInTheirOrganization (fix round 1, finding 3):
// a shared template is projected into each organization as its own
// job_templates row, and the rules hang off that row. Organization A's
// rules on its projection are set like any template's and never reach
// organization B's manual run of its own projection of the same
// definition.
func TestSharedTemplateRulesStayInTheirOrganization(t *testing.T) {
	w := newRunOwners(t, "run-owners-shared-a")
	pool := w.d.Pool()
	repo, def := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO shared_repos (id, name, url, branch) VALUES ($1, 'shared-run-rules', 'https://example.test/shared.git', 'main')`, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO shared_job_templates (id, name, shared_repo_id, playbook_path) VALUES ($1, 'shared patch', $2, 'site.yml')`, def, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE job_templates SET shared_template_id = $1 WHERE id = $2`, def, w.tmpl); err != nil {
		t.Fatal(err)
	}
	// Organization A sets rules on its projection after it became one.
	if _, err := w.svc.SetTemplateRules(db.WithOrgScope(ctx, w.org), w.org, w.tmpl, []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chC.ID}}}, nil); err != nil {
		t.Fatalf("rules on A's projection: %v", err)
	}

	// Organization B projects the same definition and has a channel, but
	// no rules.
	orgB := seedOrg(t, w.d, "run-owners-shared-b")
	q := gen.New(pool)
	inline := "- hosts: all\n  tasks: []\n"
	pb, err := q.CreatePlaybook(ctx, gen.CreatePlaybookParams{ID: uuid.Must(uuid.NewV7()), OrgID: orgB, Inline: &inline, Source: "editor"})
	if err != nil {
		t.Fatal(err)
	}
	tmplB, err := q.InsertTemplate(ctx, gen.InsertTemplateParams{ID: uuid.Must(uuid.NewV7()), OrgID: orgB, Name: "shared patch", PlaybookID: db.NullUUID(&pb.ID), Scope: []byte(`{}`), ExtraVars: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE job_templates SET shared_template_id = $1 WHERE id = $2`, def, tmplB.ID); err != nil {
		t.Fatal(err)
	}
	seedChannel(t, w.d, orgB)

	runB := jobs.RunGroupResult{OrgID: orgB, GroupID: uuid.Must(uuid.NewV7()), FirstJobID: uuid.Must(uuid.NewV7()), TemplateID: &tmplB.ID,
		Trigger: jobs.TriggerManual, Status: jobs.StatusFailed}
	if err := w.d.WithWriteTx(ctx, orgB, func(ctx context.Context) error { return w.outbox.RunGroupFinished(ctx, runB) }); err != nil {
		t.Fatal(err)
	}
	var inB int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM notification_deliveries WHERE event_key = $1`, "run:"+runB.GroupID.String()).Scan(&inB); err != nil {
		t.Fatal(err)
	}
	if inB != 0 {
		t.Fatalf("B's run of its projection queued %d deliveries, want none (A's rules are A's)", inB)
	}
	runA := w.run(jobs.TriggerManual, nil, jobs.StatusFailed, false)
	w.finish(t, runA)
	if got := w.queuedFor(t, runA.GroupID); len(got) != 1 || got[0].channel != w.chC.ID {
		t.Fatalf("A's run of its projection queued %v, want C", channelsOf(got))
	}
}

// TestTemplateRuleScopeAndOrgRunRulesRoundTrip (backlog 2.157): a template's
// rule scope is stored per channel, the organization's run rules round-trip
// merged per channel, and an unknown channel is invalid input (R7).
func TestTemplateRuleScopeAndOrgRunRulesRoundTrip(t *testing.T) {
	w := newOutboxWorld(t, "run-rules-scope")
	scoped := db.WithOrgScope(ctx, w.org)
	tmpl := w.rootTemplate(t)
	set, err := w.svc.SetTemplateRules(scoped, w.org, tmpl,
		[]notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID, w.chB.ID}}}, []uuid.UUID{w.chB.ID})
	if err != nil || len(set.AllRuns) != 1 || set.AllRuns[0] != w.chB.ID {
		t.Fatalf("set = %+v, %v", set, err)
	}
	runs := map[uuid.UUID]string{}
	rows, err := w.d.Pool().Query(ctx, `SELECT channel_id, runs FROM template_notifications WHERE template_id = $1`, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var r string
		if err := rows.Scan(&id, &r); err != nil {
			t.Fatal(err)
		}
		runs[id] = r
	}
	if runs[w.chA.ID] != "manual" || runs[w.chB.ID] != "all" {
		t.Fatalf("runs = %v", runs)
	}
	read, err := w.svc.TemplateRules(scoped, w.org, tmpl)
	if err != nil || len(read.AllRuns) != 1 || read.AllRuns[0] != w.chB.ID {
		t.Fatalf("read = %+v, %v", read, err)
	}

	views, err := w.svc.SetOrgRunRules(scoped, w.org, []notify.Rule{
		{On: notify.CategoryFailure, Channels: []uuid.UUID{w.chA.ID}},
		{On: notify.CategoryChange, Channels: []uuid.UUID{w.chA.ID}},
	})
	if err != nil || len(views) != 2 || views[0].Channels[0].ID != w.chA.ID {
		t.Fatalf("org rules = %+v, %v", views, err)
	}
	if again, err := w.svc.OrgRunRules(scoped, w.org); err != nil || len(again) != 2 {
		t.Fatalf("org read = %+v, %v", again, err)
	}
	_, err = w.svc.SetOrgRunRules(scoped, w.org, []notify.Rule{{On: notify.CategoryFailure, Channels: []uuid.UUID{uuid.Must(uuid.NewV7())}}})
	if !errors.Is(err, notify.ErrInvalidInput) || errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("unknown channel = %v", err)
	}
	if views, err := w.svc.SetOrgRunRules(scoped, w.org, nil); err != nil || len(views) != 0 {
		t.Fatalf("clearing = %+v, %v", views, err)
	}
}
