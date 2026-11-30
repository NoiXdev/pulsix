package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/templates"
	"github.com/noixdev/pulsix/internal/triggers"
)

// startJobs posts body to url, wants 202 and returns the started jobs.
func startJobs(t *testing.T, c *http.Client, url string, body any) []jobDTO {
	t.Helper()
	resp := postJSON(t, c, url, body)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST %s: status %d, body %s", url, resp.StatusCode, mustReadBody(t, resp))
	}
	var out struct {
		Jobs []jobDTO `json:"jobs"`
	}
	decodeInto(t, resp, &out)
	return out.Jobs
}

// lastAudit reads the newest audit row of action (e.g. "POST runJobTemplate").
func (f runFixture) lastAudit(t *testing.T, action string) (summary string, meta map[string]any) {
	t.Helper()
	var raw []byte
	if err := f.s.DB.Pool().QueryRow(context.Background(),
		`SELECT summary, meta FROM audit_events WHERE org_id = $1 AND action = $2 ORDER BY at DESC, id DESC LIMIT 1`, f.orgID, action).Scan(&summary, &raw); err != nil {
		t.Fatalf("audit %s: %v", action, err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	return summary, meta
}

// jobHosts reads a job's target hosts through the service.
func (f runFixture) jobHosts(t *testing.T, id string) []uuid.UUID {
	t.Helper()
	j, err := f.s.Deps.Jobs.Get(db.WithOrgScope(context.Background(), f.orgID), f.orgID, mustUUID(t, id))
	if err != nil {
		t.Fatal(err)
	}
	return j.HostIDs
}

func isDryRun(j jobDTO) bool { return j.CheckMode != nil && *j.CheckMode && j.DryRun != nil }

func (f runFixture) templateDryRunURL(id uuid.UUID) string {
	return f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + id.String() + "/dry-run"
}

// TestTemplateDryRun (backlog 2.150): POST .../job-templates/{id}/dry-run
// starts a manual check-mode run, diff on unless turned off, narrowed to
// one host when asked; the template's follow-ups are not planned, and the
// audit row says it was a dry run. Permission as running the template.
func TestTemplateDryRun(t *testing.T) {
	f := newRunFixture(t, "tpl-dry-run")
	next := f.followUpTemplate(t, "after")
	tmpl := f.followUpTemplate(t, "with-follow-ups", next)

	dry := startJobs(t, f.operatorC, f.templateDryRunURL(tmpl), nil)
	if len(dry) != 1 || !isDryRun(dry[0]) || !dry[0].DryRun.Diff || dry[0].Trigger != "manual" {
		t.Fatalf("dry run = %+v", dry)
	}
	if rows := f.followUpRows(t, dry[0].RunGroupID); len(rows) != 0 {
		t.Fatalf("follow-ups planned for a dry run: %v", rows)
	}
	summary, meta := f.lastAudit(t, "POST dryRunJobTemplate")
	if !strings.Contains(summary, "dry run") || meta["check_mode"] != true || meta["diff"] != true {
		t.Fatalf("audit = %q %v", summary, meta)
	}

	noDiff := startJobs(t, f.operatorC, f.templateDryRunURL(f.templateID), map[string]any{"diff": false, "host_id": f.hostA.String()})
	if len(noDiff) != 1 || !isDryRun(noDiff[0]) || noDiff[0].DryRun.Diff {
		t.Fatalf("dry run without diff = %+v", noDiff)
	}
	if got := f.jobHosts(t, noDiff[0].ID); len(got) != 1 || got[0] != f.hostA {
		t.Fatalf("dry run on one host targets %v, want %s", got, f.hostA)
	}

	real := startJobs(t, f.operatorC, f.runURLFor(tmpl), map[string]any{})
	if len(real) != 1 || real[0].CheckMode == nil || *real[0].CheckMode || real[0].DryRun != nil {
		t.Fatalf("real run = %+v", real)
	}
	if summary, meta := f.lastAudit(t, "POST runJobTemplate"); strings.Contains(summary, "dry run") || meta["check_mode"] != nil {
		t.Fatalf("real run audit = %q %v", summary, meta)
	}
	if resp := postJSON(t, f.viewerC, f.templateDryRunURL(f.templateID), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer dry run: status %d", resp.StatusCode)
	}
}

// TestRealStartsRefuseCheckMode (fix round 1): the real template run and
// retry routes take no check_mode or diff; either is refused before
// anything runs, so a dry run can only start on its own path.
func TestRealStartsRefuseCheckMode(t *testing.T) {
	f := newRunFixture(t, "real-refuse-check")
	failed := runJob(t, f.operatorC, f.runURL())[0]
	finishJob(t, f.s, f.zoneA, mustUUID(t, failed.ID), jobs.StatusFailed, map[string]any{
		jobs.StatsFailedHosts: []any{f.hostA.String()}, jobs.StatsUnreachableHosts: []any{},
	}, "playbook failed")
	before := f.countJobs(t)
	for _, url := range []string{f.runURL(), f.baseURL() + "/" + failed.ID + "/retry-failed"} {
		for _, body := range []map[string]any{{"check_mode": true}, {"check_mode": false}, {"diff": true}} {
			resp := postJSON(t, f.operatorC, url, body)
			if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "unexpected property") {
				t.Fatalf("POST %s %v: status %d %s, want 422", url, body, resp.StatusCode, body)
			}
		}
	}
	if got := f.countJobs(t); got != before {
		t.Fatalf("jobs %d → %d, want none started", before, got)
	}
}

// TestRunStartRoutesRefuseUnknownFields (fix round 1, version skew): every
// real and dry-run start route refuses a body field it does not know with
// 422. The dry-run paths rely on it (an older manager answers them 404),
// and so does the claim that a newer client's fields never reach an
// older route silently: a route set to allow additional properties would
// break this test.
func TestRunStartRoutesRefuseUnknownFields(t *testing.T) {
	f := newRunFixture(t, "start-unknown-field")
	failed := runJob(t, f.operatorC, f.runURL())[0]
	finishJob(t, f.s, f.zoneA, mustUUID(t, failed.ID), jobs.StatusFailed, map[string]any{
		jobs.StatsFailedHosts: []any{f.hostA.String()}, jobs.StatsUnreachableHosts: []any{},
	}, "playbook failed")
	sched := postJSON(t, f.operatorC, f.schedulesURL(), f.scheduleBody("Nightly"))
	var created struct {
		Schedule scheduleOut `json:"schedule"`
	}
	decodeInto(t, sched, &created)
	tr := f.createTrigger(t, func(in *triggers.Input) { in.SettleSeconds = 600 })
	body := []byte(`{"ref":"v1"}`)
	hook(t, tr.URL, body, signedHeaders(tr, body))

	before := f.countJobs(t)
	for _, url := range []string{
		f.runURL(),
		f.baseURL() + "/" + failed.ID + "/retry-failed",
		f.templateDryRunURL(f.templateID),
		f.baseURL() + "/" + failed.ID + "/retry-failed/dry-run",
		f.schedulesURL() + "/" + created.Schedule.ID + "/dry-run",
		f.triggersURL() + "/" + tr.Trigger.ID.String() + "/pending/dry-run",
	} {
		resp := postJSON(t, f.operatorC, url, map[string]any{"from_a_newer_client": true})
		if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "unexpected property") {
			t.Fatalf("POST %s with an unknown field: status %d %s, want 422", url, resp.StatusCode, body)
		}
	}
	if got := f.countJobs(t); got != before {
		t.Fatalf("jobs %d → %d, want none started", before, got)
	}
}

// TestTemplateDryRunTakesNoFollowUpsOrEnrollment: the dry-run route has no
// follow_ups or enroll_host_ids (a dry run starts and enrols none).
func TestTemplateDryRunTakesNoFollowUpsOrEnrollment(t *testing.T) {
	f := newRunFixture(t, "tpl-dry-run-refuse")
	before := f.countJobs(t)
	for name, body := range map[string]map[string]any{
		"follow-ups":   {"follow_ups": []string{}},
		"enroll hosts": {"enroll_host_ids": []string{f.hostA.String()}},
		"check_mode":   {"check_mode": true},
	} {
		resp := postJSON(t, f.operatorC, f.templateDryRunURL(f.templateID), body)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d, body %s", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	if got := f.countJobs(t); got != before {
		t.Fatalf("jobs %d → %d, want none started", before, got)
	}
}

// TestRetryFailedDryRun: POST .../jobs/{id}/retry-failed/dry-run checks a
// real run's failed hosts (only those hosts, check mode, no follow-ups
// copied); a dry run's own failures still cannot be retried at all.
func TestRetryFailedDryRun(t *testing.T) {
	f := newRunFixture(t, "retry-dry-run")
	tmpl, err := f.s.Deps.Templates.Create(db.WithOrgScope(context.Background(), f.orgID), f.orgID, templates.CreateInput{
		Name: "deploy-both", PlaybookID: f.playbook, Scope: templates.Scope{HostIDs: []uuid.UUID{f.hostA, f.hostB}},
	})
	if err != nil {
		t.Fatal(err)
	}
	started := runJob(t, f.operatorC, f.runURLFor(tmpl.ID))
	failed := started[0]
	host := zoneHost(t, f, failed.ZoneID)
	finishJob(t, f.s, mustUUID(t, failed.ZoneID), mustUUID(t, failed.ID), jobs.StatusFailed, map[string]any{
		jobs.StatsFailedHosts: []any{host.String()}, jobs.StatsUnreachableHosts: []any{},
	}, "playbook failed")
	dryURL := f.baseURL() + "/" + failed.ID + "/retry-failed/dry-run"

	if resp := postJSON(t, f.viewerC, dryURL, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer: status %d", resp.StatusCode)
	}
	dry := startJobs(t, f.operatorC, dryURL, nil)
	if len(dry) != 1 || !isDryRun(dry[0]) || !dry[0].DryRun.Diff {
		t.Fatalf("retry dry run = %+v", dry)
	}
	if got := f.jobHosts(t, dry[0].ID); len(got) != 1 || got[0] != host {
		t.Fatalf("retry dry run hosts = %v, want only the failed host %s", got, host)
	}
	if summary, meta := f.lastAudit(t, "POST dryRunRetryFailedJobs"); !strings.Contains(summary, "dry run") || meta["check_mode"] != true {
		t.Fatalf("audit = %q %v", summary, meta)
	}
	if noDiff := startJobs(t, f.operatorC, dryURL, map[string]any{"diff": false}); !isDryRun(noDiff[0]) || noDiff[0].DryRun.Diff {
		t.Fatalf("retry dry run without diff = %+v", noDiff)
	}

	// The dry run fails too (a worker announcing check mode would claim
	// it; written straight to the row here): retrying it is refused, as a
	// dry run or not.
	if _, err := f.s.DB.Pool().Exec(context.Background(),
		`UPDATE jobs SET status = 'failed', finished_at = now(), stats = jsonb_build_object('failed_hosts', jsonb_build_array($2::text)) WHERE id = $1`,
		dry[0].ID, host.String()); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{f.baseURL() + "/" + dry[0].ID + "/retry-failed/dry-run", f.baseURL() + "/" + dry[0].ID + "/retry-failed"} {
		if resp := postJSON(t, f.operatorC, url, nil); resp.StatusCode != http.StatusConflict {
			t.Fatalf("retry of a dry run %s: status %d", url, resp.StatusCode)
		}
	}
}

// TestScheduleDryRun: a schedule's dry run starts a manual check-mode run
// of its template as the person, records no schedule run, needs what run
// now needs, and is audited as a dry run.
func TestScheduleDryRun(t *testing.T) {
	f := newRunFixture(t, "sched-dry-run")
	body := f.scheduleBody("Nightly")
	body["limit"] = "web-1"
	resp := postJSON(t, f.operatorC, f.schedulesURL(), body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatal(mustReadBody(t, resp))
	}
	var created struct {
		Schedule scheduleOut `json:"schedule"`
	}
	decodeInto(t, resp, &created)
	url := f.schedulesURL() + "/" + created.Schedule.ID

	if resp := postJSON(t, f.viewerC, url+"/dry-run", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer: status %d", resp.StatusCode)
	}
	dry := startJobs(t, f.operatorC, url+"/dry-run", nil)
	if len(dry) != 1 || !isDryRun(dry[0]) || !dry[0].DryRun.Diff || dry[0].Trigger != "manual" || dry[0].TriggerRef != "" {
		t.Fatalf("dry run = %+v", dry)
	}
	if noDiff := startJobs(t, f.operatorC, url+"/dry-run", map[string]any{"diff": false}); !isDryRun(noDiff[0]) || noDiff[0].DryRun.Diff {
		t.Fatalf("dry run without diff = %+v", noDiff)
	}
	var runs struct {
		Runs []struct {
			Outcome string `json:"outcome"`
		} `json:"runs"`
	}
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url+"/runs", nil), &runs)
	if len(runs.Runs) != 0 {
		t.Fatalf("schedule runs = %+v, want none for dry runs", runs.Runs)
	}
	if summary, meta := f.lastAudit(t, "POST dryRunSchedule"); !strings.Contains(summary, "dry run") || meta["check_mode"] != true || meta["diff"] != false {
		t.Fatalf("audit = %q %v", summary, meta)
	}
	if resp := postJSON(t, f.operatorC, f.schedulesURL()+"/"+uuid.Must(uuid.NewV7()).String()+"/dry-run", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown schedule: status %d", resp.StatusCode)
	}
}

// TestTriggerPendingDryRun: a dry run of a trigger's collected run leaves
// that run waiting; a repository sync trigger's is refused, and the
// permission is the run-now one.
func TestTriggerPendingDryRun(t *testing.T) {
	f := newRunFixture(t, "trig-dry-run")
	tr := f.createTrigger(t, func(in *triggers.Input) { in.SettleSeconds = 600 })
	url := f.triggersURL() + "/" + tr.Trigger.ID.String()
	if resp := postJSON(t, f.operatorC, url+"/pending/dry-run", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("nothing pending: status %d", resp.StatusCode)
	}
	body := []byte(`{"ref":"v1"}`)
	if resp := hook(t, tr.URL, body, signedHeaders(tr, body)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("hook: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	if resp := postJSON(t, f.viewerC, url+"/pending/dry-run", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer: status %d", resp.StatusCode)
	}
	dry := startJobs(t, f.operatorC, url+"/pending/dry-run", map[string]any{})
	if len(dry) != 1 || !isDryRun(dry[0]) || dry[0].Trigger != "manual" {
		t.Fatalf("dry run = %+v", dry)
	}
	var p pendingDTO
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, url+"/pending", nil), &p)
	if p.Pending == nil || p.Pending.Deliveries != 1 {
		t.Fatalf("pending after the dry run = %+v, want it still waiting", p.Pending)
	}
	if summary, meta := f.lastAudit(t, "POST dryRunPendingTrigger"); !strings.Contains(summary, "dry run") || meta["check_mode"] != true {
		t.Fatalf("audit = %q %v", summary, meta)
	}

	repo := f.createRepo(t, "infra")
	sync := f.createTrigger(t, func(in *triggers.Input) {
		in.Kind, in.TemplateID, in.Mapping, in.SettleSeconds = triggers.KindRepoSync, nil, triggers.Mapping{}, 600
		id := uuid.MustParse(repo)
		in.RepoID = &id
	})
	resp := postJSON(t, f.operatorC, f.triggersURL()+"/"+sync.Trigger.ID.String()+"/pending/dry-run", nil)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(mustReadBody(t, resp), "repository sync") {
		t.Fatalf("repo sync dry run: status %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
}

// TestTriggerDryRunClaimsKeywordValuesAsTheRealRunDoes (fix round 1,
// finding 2): a trigger mapping onto a playbook keyword (environment) is
// a webhook value. Its collected run's dry run is a manual run, yet the
// claim judges the values by where they came from: the worker gets the
// check-mode job with the value inert, as the real run would.
func TestTriggerDryRunClaimsKeywordValuesAsTheRealRunDoes(t *testing.T) {
	f := newRunFixture(t, "trig-dry-run-keyword")
	tr := f.createTrigger(t, func(in *triggers.Input) {
		in.SettleSeconds = 600
		in.Mapping = triggers.Mapping{ExtraVars: map[string]string{"environment": "$.env"}}
	})
	body := []byte(`{"env":"staging"}`)
	if resp := hook(t, tr.URL, body, signedHeaders(tr, body)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("hook: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	dry := startJobs(t, f.operatorC, f.triggersURL()+"/"+tr.Trigger.ID.String()+"/pending/dry-run", nil)
	if len(dry) != 1 || !isDryRun(dry[0]) || dry[0].Trigger != "manual" {
		t.Fatalf("dry run = %+v", dry)
	}
	worker := uuid.Must(uuid.NewV7())
	if _, err := f.s.DB.Pool().Exec(context.Background(),
		`INSERT INTO workers (id, org_id, zone_id, name, cert_serial) VALUES ($1, $2, $3, $4, $5)`,
		worker, f.orgID, f.zoneA, "w-keyword", "serial-"+worker.String()); err != nil {
		t.Fatal(err)
	}
	claim, err := f.s.Queue.ClaimFor(context.Background(), worker, f.orgID, []uuid.UUID{f.zoneA}, "v1", jobs.ClaimCaps{SupportsCheckMode: true})
	if err != nil || claim == nil {
		t.Fatalf("claim = %+v, %v; want the dry run claimed", claim, err)
	}
	if claim.Job.GetId() != dry[0].ID || !claim.Job.GetCheck() {
		t.Fatalf("claimed %s check %v, want the dry run %s", claim.Job.GetId(), claim.Job.GetCheck(), dry[0].ID)
	}
	if v := claim.Job.GetExtraVars()["environment"]; v != `{"__ansible_unsafe":"staging"}` {
		t.Fatalf("claimed environment = %s, want the collected value, inert", v)
	}
}

// TestDryRunOfAnEnrollingTemplate (fix round 1, finding 3): a template
// with agent enrollment is dry-run without any enrollment confirmation
// (a check run mints no tokens), and the job stores no list; the route has
// no enroll_host_ids, so even the list the preview names is refused. The
// retry dry run of such a template's failed hosts does the same.
func TestDryRunOfAnEnrollingTemplate(t *testing.T) {
	f := newRunRequestFixture(t, "enrol-dry-run")
	failed := runJob(t, f.operatorC, f.runURLFor(f.templateID))[0]
	finishJob(t, f.s, f.zoneA, mustUUID(t, failed.ID), jobs.StatusFailed, map[string]any{
		jobs.StatsFailedHosts: []any{f.hostA.String()}, jobs.StatsUnreachableHosts: []any{},
	}, "playbook failed")
	f.enrolOn(t)
	// The real start asks for the confirmation (409 with the list).
	if resp := postJSON(t, f.operatorC, f.runURLFor(f.templateID), nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("real run without confirmation = %d, want 409", resp.StatusCode)
	}
	before := f.countJobs(t)
	resp := postJSON(t, f.operatorC, f.templateDryRunURL(f.templateID), map[string]any{"enroll_host_ids": []string{f.hostA.String()}})
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "enroll_host_ids") {
		t.Fatalf("dry run with the previewed list = %d %s, want 422 naming the field", resp.StatusCode, body)
	}
	if got := f.countJobs(t); got != before {
		t.Fatalf("jobs %d → %d after a refusal", before, got)
	}
	for name, url := range map[string]string{
		"template": f.templateDryRunURL(f.templateID),
		"retry":    f.baseURL() + "/" + failed.ID + "/retry-failed/dry-run",
	} {
		dry := startJobs(t, f.operatorC, url, nil)
		j, err := f.s.Deps.Jobs.Get(f.scoped, f.orgID, mustUUID(t, dry[0].ID))
		if err != nil || !j.CheckMode || j.EnrollHostIDs != nil {
			t.Fatalf("%s dry run job = check %v enrols %v, %v; want check mode and no list", name, j.CheckMode, j.EnrollHostIDs, err)
		}
	}
}

// TestRetryDryRunRepeatsARunRequestsExtraVars (fix round 1, finding 3):
// the dry run of a failed run an approved request started repeats the
// request's extra vars, as the real retry does, in check mode; the worker
// gets them inert.
func TestRetryDryRunRepeatsARunRequestsExtraVars(t *testing.T) {
	f := newRunRequestFixture(t, "rr-retry-dry-vars")
	f.overridesTemplate(t)
	created := f.tryRequest(t, map[string]any{"extra_vars": map[string]any{"version": "1.2"}, "host_ids": []string{f.hostA.String()}})
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body)
	}
	var out runRequestDetail
	if err := json.Unmarshal(created.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if resp := f.approve(t, f.adminC, out.Request.ID, f.detail(t, out.Request.ID).Fingerprint); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	worker := uuid.Must(uuid.NewV7())
	if _, err := f.s.DB.Pool().Exec(context.Background(),
		`INSERT INTO workers (id, org_id, zone_id, name, cert_serial) VALUES ($1, $2, $3, $4, $5)`,
		worker, f.orgID, f.zoneA, "w-retry-dry", "serial-"+worker.String()); err != nil {
		t.Fatal(err)
	}
	claim, err := f.s.Queue.ClaimFor(context.Background(), worker, f.orgID, []uuid.UUID{f.zoneA}, "v1", jobs.ClaimCaps{SupportsCheckMode: true})
	if err != nil || claim == nil {
		t.Fatalf("claim the run = %+v %v", claim, err)
	}
	if err := f.s.Queue.FinishFor(context.Background(), jobs.WorkerRef{ID: worker, OrgID: f.orgID, ZoneID: f.zoneA}, uuid.MustParse(claim.Job.GetId()), jobs.StatusFailed,
		map[string]any{jobs.StatsFailedHosts: []any{f.hostA.String()}, jobs.StatsUnreachableHosts: []any{}}, "playbook failed"); err != nil {
		t.Fatal(err)
	}

	dry := startJobs(t, f.operatorC, f.baseURL()+"/"+claim.Job.GetId()+"/retry-failed/dry-run", nil)
	if len(dry) != 1 || !isDryRun(dry[0]) {
		t.Fatalf("retry dry run = %+v", dry)
	}
	again, err := f.s.Queue.ClaimFor(context.Background(), worker, f.orgID, []uuid.UUID{f.zoneA}, "v1", jobs.ClaimCaps{SupportsCheckMode: true})
	if err != nil || again == nil || again.Job.GetId() != dry[0].ID {
		t.Fatalf("claim the retry dry run = %+v %v", again, err)
	}
	if !again.Job.GetCheck() || again.Job.GetExtraVars()["version"] != `{"__ansible_unsafe":"1.2"}` {
		t.Fatalf("retry dry run: check %v version %s, want check mode with the request's value, inert", again.Job.GetCheck(), again.Job.GetExtraVars()["version"])
	}
}
