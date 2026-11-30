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

// TestTemplateRunDryRun (backlog 2.150): the template run route starts a
// dry run with check_mode, diff on unless turned off, narrowed to one host
// when asked; the template's follow-ups are not planned, and the audit row
// says it was a dry run. Without check_mode the run is real, as before.
func TestTemplateRunDryRun(t *testing.T) {
	f := newRunFixture(t, "tpl-dry-run")
	next := f.followUpTemplate(t, "after")
	tmpl := f.followUpTemplate(t, "with-follow-ups", next)

	dry := startJobs(t, f.operatorC, f.runURLFor(tmpl), map[string]any{"check_mode": true})
	if len(dry) != 1 || !isDryRun(dry[0]) || !dry[0].DryRun.Diff || dry[0].Trigger != "manual" {
		t.Fatalf("dry run = %+v", dry)
	}
	if rows := f.followUpRows(t, dry[0].RunGroupID); len(rows) != 0 {
		t.Fatalf("follow-ups planned for a dry run: %v", rows)
	}
	summary, meta := f.lastAudit(t, "POST runJobTemplate")
	if !strings.Contains(summary, "dry run") || meta["check_mode"] != true || meta["diff"] != true {
		t.Fatalf("audit = %q %v", summary, meta)
	}

	noDiff := startJobs(t, f.operatorC, f.runURL(), map[string]any{"check_mode": true, "diff": false, "host_id": f.hostA.String()})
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
	if resp := postJSON(t, f.viewerC, f.runURL(), map[string]any{"check_mode": true}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer dry run: status %d", resp.StatusCode)
	}
}

// TestTemplateRunDryRunRefusals: follow-ups or agent enrollment hosts
// with check_mode, and diff without it, are refused before anything runs.
func TestTemplateRunDryRunRefusals(t *testing.T) {
	f := newRunFixture(t, "tpl-dry-run-refuse")
	before := f.countJobs(t)
	for name, body := range map[string]map[string]any{
		"follow-ups":      {"check_mode": true, "follow_ups": []string{}},
		"enroll hosts":    {"check_mode": true, "enroll_host_ids": []string{f.hostA.String()}},
		"diff, no check":  {"diff": true},
		"diff false only": {"diff": false},
	} {
		resp := postJSON(t, f.operatorC, f.runURL(), body)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d, body %s", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	if got := f.countJobs(t); got != before {
		t.Fatalf("jobs %d → %d, want none started", before, got)
	}
}

// TestRetryFailedDryRun: a real run's failed hosts can be retried as a
// dry run (only those hosts, check mode, no follow-ups copied); a dry
// run's own failures still cannot be retried at all.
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
	retryURL := f.baseURL() + "/" + failed.ID + "/retry-failed"

	if resp := postJSON(t, f.viewerC, retryURL, map[string]any{"check_mode": true}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer: status %d", resp.StatusCode)
	}
	if resp := postJSON(t, f.operatorC, retryURL, map[string]any{"diff": true}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("diff without check: status %d", resp.StatusCode)
	}
	dry := startJobs(t, f.operatorC, retryURL, map[string]any{"check_mode": true})
	if len(dry) != 1 || !isDryRun(dry[0]) || !dry[0].DryRun.Diff {
		t.Fatalf("retry dry run = %+v", dry)
	}
	if got := f.jobHosts(t, dry[0].ID); len(got) != 1 || got[0] != host {
		t.Fatalf("retry dry run hosts = %v, want only the failed host %s", got, host)
	}
	if summary, meta := f.lastAudit(t, "POST retryFailedJobs"); !strings.Contains(summary, "dry run") || meta["check_mode"] != true {
		t.Fatalf("audit = %q %v", summary, meta)
	}

	// The dry run fails too (a worker announcing check mode would claim
	// it; written straight to the row here): retrying it is refused, as a
	// dry run or not.
	if _, err := f.s.DB.Pool().Exec(context.Background(),
		`UPDATE jobs SET status = 'failed', finished_at = now(), stats = jsonb_build_object('failed_hosts', jsonb_build_array($2::text)) WHERE id = $1`,
		dry[0].ID, host.String()); err != nil {
		t.Fatal(err)
	}
	for _, body := range []map[string]any{{"check_mode": true}, {}} {
		if resp := postJSON(t, f.operatorC, f.baseURL()+"/"+dry[0].ID+"/retry-failed", body); resp.StatusCode != http.StatusConflict {
			t.Fatalf("retry of a dry run %v: status %d", body, resp.StatusCode)
		}
	}
}
