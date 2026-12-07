package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func (f runFixture) orgRunRulesURL() string {
	return f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/run-notifications"
}

// failRun starts a manual run of the fixture's template and finishes it
// failed.
func (f runFixture) failRun(t *testing.T) {
	t.Helper()
	started := runJob(t, f.operatorC, f.runURL())
	jobID := uuid.MustParse(started[0].ID)
	if _, err := f.s.DB.Pool().Exec(context.Background(), `UPDATE jobs SET status = 'running', started_at = now() WHERE id = $1`, jobID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Queue.Finish(context.Background(), jobID, "failed", map[string]any{"changed_hosts": []string{f.hostA.String()}}, "exited with code 2"); err != nil {
		t.Fatal(err)
	}
}

// TestOrgRunNotificationRules (backlog 2.157): the organization's run rules
// round-trip, need channels.read / channels.write, refuse skipped and
// foreign channels, are audited, and notify a run that has no template rule.
func TestOrgRunNotificationRules(t *testing.T) {
	f := newRunFixture(t, "org-run-rules")
	a := f.channel(t, "ops-hook")
	url := f.orgRunRulesURL()
	body := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{a}}}}

	if resp := requestJSON(t, f.viewerC, http.MethodGet, url, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer get = %d", resp.StatusCode)
	}
	var empty runRulesOut
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url, nil), &empty)
	if empty.Rules == nil || len(empty.Rules) != 0 {
		t.Fatalf("empty rules = %+v", empty)
	}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, url, body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator put = %d", resp.StatusCode)
	}
	if resp := requestJSON(t, f.adminC, http.MethodPut, url, body); resp.StatusCode != http.StatusOK {
		t.Fatal(mustReadBody(t, resp))
	}
	var got runRulesOut
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url, nil), &got)
	if len(got.Rules) != 1 || got.Rules[0].On != "failure" || got.Rules[0].Channels[0].Name != "ops-hook" {
		t.Fatalf("rules = %+v", got)
	}

	skipped := map[string]any{"rules": []map[string]any{{"on": "skipped", "channels": []string{a}}}}
	if resp := requestJSON(t, f.adminC, http.MethodPut, url, skipped); resp.StatusCode != http.StatusUnprocessableEntity && resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("skipped = %d", resp.StatusCode)
	}
	unknown := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{uuid.Must(uuid.NewV7()).String()}}}}
	if resp := requestJSON(t, f.adminC, http.MethodPut, url, unknown); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown channel = %d", resp.StatusCode)
	}
	ownerB := f.s.SeedUser("org-run-rules-b@example.test", "correct horse battery")
	foreign := f.s.SeedChannel(t, f.s.SeedOrg("org-run-rules-other", ownerB))
	other := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{foreign.String()}}}}
	if resp := requestJSON(t, f.adminC, http.MethodPut, url, other); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("another org's channel = %d", resp.StatusCode)
	}
	bad := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{"not-a-uuid"}}}}
	if resp := requestJSON(t, f.adminC, http.MethodPut, url, bad); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad channel id = %d", resp.StatusCode)
	}
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url, nil), &got)
	if len(got.Rules) != 1 || got.Rules[0].Channels[0].ID != a {
		t.Fatalf("a refused PUT changed the rules: %+v", got)
	}

	var n int
	if err := f.s.DB.Pool().QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = 'PUT setOrgRunNotifications'`, f.orgID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows = %d, %v", n, err)
	}

	// A manual run of a template without rules still reaches the org rule.
	f.failRun(t)
	if log := f.deliveriesOf(t, a); len(log.Deliveries) != 1 || log.Deliveries[0].EventKind != "run.finished" {
		t.Fatalf("deliveries = %+v, want one run.finished", log.Deliveries)
	}
}

// TestOrgRunRuleAndTemplateRuleShareOneDelivery: a channel named by the org
// rule and the template's rule gets one message per run.
func TestOrgRunRuleAndTemplateRuleShareOneDelivery(t *testing.T) {
	f := newRunFixture(t, "org-run-rules-dedup")
	a := f.channel(t, "ops-hook")
	rules := []map[string]any{{"on": "failure", "channels": []string{a}}}
	tmplURL := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + f.templateID.String() + "/notifications"
	if resp := requestJSON(t, f.adminC, http.MethodPut, f.orgRunRulesURL(), map[string]any{"rules": rules}); resp.StatusCode != http.StatusOK {
		t.Fatal(mustReadBody(t, resp))
	}
	if resp := requestJSON(t, f.adminC, http.MethodPut, tmplURL, map[string]any{"rules": rules, "all_runs": []string{a}}); resp.StatusCode != http.StatusOK {
		t.Fatal(mustReadBody(t, resp))
	}
	f.failRun(t)
	if log := f.deliveriesOf(t, a); len(log.Deliveries) != 1 {
		t.Fatalf("deliveries = %+v, want exactly one", log.Deliveries)
	}
}
