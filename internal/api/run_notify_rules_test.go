package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

type runRulesOut struct {
	Rules []struct {
		On       string `json:"on"`
		Channels []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"channels"`
	} `json:"rules"`
}

type deliveryLog struct {
	Deliveries []struct {
		EventKind string `json:"event_kind"`
		Status    string `json:"status"`
	} `json:"deliveries"`
}

// channel creates a webhook channel through the API and returns its id.
func (f runFixture) channel(t *testing.T, name string) string {
	t.Helper()
	hook := map[string]any{"kind": "webhook", "name": name, "webhook": map[string]any{"url": "https://hooks.example.test/" + name}}
	var ch struct {
		Channel channelOut `json:"channel"`
	}
	decodeInto(t, postJSON(t, f.adminC, f.channelsURL(), hook), &ch)
	return ch.Channel.ID
}

func (f runFixture) deliveriesOf(t *testing.T, channelID string) deliveryLog {
	t.Helper()
	var log deliveryLog
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, f.channelsURL()+"/"+channelID+"/deliveries", nil), &log)
	return log
}

// templatesWriteToken is an assistant token of a new operator with the
// templates.write area: it may change templates but no area grants
// channels.read.
func (f runFixture) templatesWriteToken(t *testing.T) string {
	t.Helper()
	user := f.s.SeedUser(uuid.NewString()[:8]+"@example.test", "correct horse battery")
	f.s.AddMember(f.orgID, user, tenancy.RoleOperator)
	return f.s.AssistantTokenFor(t, f.orgID, user, tenancy.RoleOperator, tenancy.AreaTemplatesWrite)
}

// TestTemplateNotificationRules (backlog 2.72): a template's rules
// round-trip, need templates.write and channels.read to change, refuse
// skipped, and a manual run of the template queues one message per
// channel.
func TestTemplateNotificationRules(t *testing.T) {
	f := newRunFixture(t, "tmpl-notify-rules")
	chID := f.channel(t, "ops-hook")
	rulesURL := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + f.templateID.String() + "/notifications"
	body := map[string]any{"rules": []map[string]any{
		{"on": "failure", "channels": []string{chID}},
		{"on": "change", "channels": []string{chID}},
	}}

	if resp := requestJSON(t, f.viewerC, http.MethodPut, rulesURL, body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer put = %d", resp.StatusCode)
	}
	if resp := f.s.Put(t, f.templatesWriteToken(t), rulesURL[len(f.s.HTTP.URL):], "", body); resp.Code != http.StatusForbidden {
		t.Fatalf("a token without channels.read put = %d", resp.Code)
	}
	skipped := map[string]any{"rules": []map[string]any{{"on": "skipped", "channels": []string{chID}}}}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, skipped); resp.StatusCode != http.StatusUnprocessableEntity && resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("skipped = %d", resp.StatusCode)
	}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, body); resp.StatusCode != http.StatusOK {
		t.Fatal(mustReadBody(t, resp))
	}
	var rules runRulesOut
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, rulesURL, nil), &rules)
	if len(rules.Rules) != 2 || rules.Rules[0].On != "failure" || rules.Rules[1].On != "change" || rules.Rules[0].Channels[0].Name != "ops-hook" {
		t.Fatalf("rules = %+v", rules)
	}
	unknown := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{uuid.Must(uuid.NewV7()).String()}}}}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, unknown); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown channel = %d", resp.StatusCode)
	}
	missing := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + uuid.Must(uuid.NewV7()).String() + "/notifications"
	if resp := requestJSON(t, f.operatorC, http.MethodGet, missing, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown template = %d", resp.StatusCode)
	}

	// A manual run that fails with a changed host queues ONE message.
	started := runJob(t, f.operatorC, f.runURL())
	jobID := uuid.MustParse(started[0].ID)
	if _, err := f.s.DB.Pool().Exec(context.Background(), `UPDATE jobs SET status = 'running', started_at = now() WHERE id = $1`, jobID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Queue.Finish(context.Background(), jobID, jobs.StatusFailed, map[string]any{"changed_hosts": []string{f.hostA.String()}}, "exited with code 2"); err != nil {
		t.Fatal(err)
	}
	if log := f.deliveriesOf(t, chID); len(log.Deliveries) != 1 || log.Deliveries[0].EventKind != "run.finished" {
		t.Fatalf("deliveries = %+v, want one queued run.finished", log.Deliveries)
	}
}

// TestTriggerNotificationRules (backlog 2.72): a template-run trigger's
// rules round-trip and its webhook runs notify under them (and not under
// the template's); a repository-sync trigger carries none.
func TestTriggerNotificationRules(t *testing.T) {
	f := newRunFixture(t, "trig-notify-rules")
	hookCh, tmplCh := f.channel(t, "hook-channel"), f.channel(t, "template-channel")
	resp := postJSON(t, f.operatorC, f.triggersURL(), map[string]any{
		"kind": "template_run", "template_id": f.templateID.String(), "name": "deploy on push", "preset": "pulsix",
	})
	var created triggerCreated
	decodeInto(t, resp, &created)
	rulesURL := f.triggersURL() + "/" + created.Trigger.ID + "/notifications"
	tmplRulesURL := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + f.templateID.String() + "/notifications"

	failure := func(ch string) map[string]any {
		return map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{ch}}}}
	}
	if resp := requestJSON(t, f.viewerC, http.MethodPut, rulesURL, failure(hookCh)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer put = %d", resp.StatusCode)
	}
	if resp := f.s.Put(t, f.templatesWriteToken(t), rulesURL[len(f.s.HTTP.URL):], "", failure(hookCh)); resp.Code != http.StatusForbidden {
		t.Fatalf("a token without channels.read put = %d", resp.Code)
	}
	for url, ch := range map[string]string{rulesURL: hookCh, tmplRulesURL: tmplCh} {
		if resp := requestJSON(t, f.operatorC, http.MethodPut, url, failure(ch)); resp.StatusCode != http.StatusOK {
			t.Fatal(mustReadBody(t, resp))
		}
	}
	var rules runRulesOut
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, rulesURL, nil), &rules)
	if len(rules.Rules) != 1 || rules.Rules[0].On != "failure" || rules.Rules[0].Channels[0].Name != "hook-channel" {
		t.Fatalf("rules = %+v", rules)
	}
	if resp := requestJSON(t, f.operatorC, http.MethodGet, f.triggersURL()+"/"+uuid.Must(uuid.NewV7()).String()+"/notifications", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown trigger = %d", resp.StatusCode)
	}

	// A repository-sync trigger starts no runs and carries no rules.
	resp = postJSON(t, f.operatorC, f.triggersURL(), map[string]any{"kind": "repo_sync", "repo_id": f.createRepo(t, "infra"), "name": "sync on push", "preset": "pulsix"})
	var sync triggerCreated
	decodeInto(t, resp, &sync)
	if resp := requestJSON(t, f.operatorC, http.MethodPut, f.triggersURL()+"/"+sync.Trigger.ID+"/notifications", failure(hookCh)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("repo sync put = %d", resp.StatusCode)
	}

	// The trigger's test call starts a webhook run; it fails and is
	// reported to the trigger's channel only.
	var test struct {
		Outcome string `json:"outcome"`
		RunID   string `json:"run_id"`
	}
	decodeInto(t, postJSON(t, f.operatorC, f.triggersURL()+"/"+created.Trigger.ID+"/test", map[string]any{"payload": map[string]any{}}), &test)
	if test.Outcome != "triggered" || test.RunID == "" {
		t.Fatalf("test call = %+v", test)
	}
	jobID := uuid.MustParse(test.RunID)
	if _, err := f.s.DB.Pool().Exec(context.Background(), `UPDATE jobs SET status = 'running', started_at = now() WHERE id = $1`, jobID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Queue.Finish(context.Background(), jobID, jobs.StatusFailed, nil, "exited with code 2"); err != nil {
		t.Fatal(err)
	}
	if log := f.deliveriesOf(t, hookCh); len(log.Deliveries) != 1 || log.Deliveries[0].EventKind != "run.finished" {
		t.Fatalf("trigger channel deliveries = %+v, want one run.finished", log.Deliveries)
	}
	if log := f.deliveriesOf(t, tmplCh); len(log.Deliveries) != 0 {
		t.Fatalf("template channel deliveries = %+v, want none for a webhook run", log.Deliveries)
	}
}

// TestRunNotificationRulesRefuseAnotherOrganizationsChannel (fix round 1,
// finding 3): a channel of another organization is as unknown as a random
// id — 400, and nothing is stored — for a template's and a trigger's
// rules alike.
func TestRunNotificationRulesRefuseAnotherOrganizationsChannel(t *testing.T) {
	f := newRunFixture(t, "run-rules-cross-org")
	ownerB := f.s.SeedUser("cross-org-b@example.test", "correct horse battery")
	foreign := f.s.SeedChannel(t, f.s.SeedOrg("run-rules-cross-org-b", ownerB))
	resp := postJSON(t, f.operatorC, f.triggersURL(), map[string]any{
		"kind": "template_run", "template_id": f.templateID.String(), "name": "deploy on push", "preset": "pulsix",
	})
	var created triggerCreated
	decodeInto(t, resp, &created)
	body := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{foreign.String()}}}}
	for _, url := range []string{
		f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + f.templateID.String() + "/notifications",
		f.triggersURL() + "/" + created.Trigger.ID + "/notifications",
	} {
		if resp := requestJSON(t, f.operatorC, http.MethodPut, url, body); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s with another organization's channel = %d, want 400", url, resp.StatusCode)
		}
		var rules runRulesOut
		decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url, nil), &rules)
		if len(rules.Rules) != 0 {
			t.Fatalf("%s stored %+v", url, rules)
		}
	}
}

type templateRulesOut struct {
	runRulesOut
	AllRuns []string `json:"all_runs"`
}

// TestTemplateNotificationRulesAllRuns (backlog 2.157): a template's rules
// can cover every run; an all_runs channel without a rule is 422, a bad id 400.
func TestTemplateNotificationRulesAllRuns(t *testing.T) {
	f := newRunFixture(t, "tmpl-notify-allruns")
	a, b := f.channel(t, "chan-a"), f.channel(t, "chan-b")
	rulesURL := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + f.templateID.String() + "/notifications"
	rules := []map[string]any{{"on": "failure", "channels": []string{a}}, {"on": "success", "channels": []string{b}}}

	var put templateRulesOut
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodPut, rulesURL, map[string]any{"rules": rules, "all_runs": []string{a, a}}), &put)
	if len(put.AllRuns) != 1 || put.AllRuns[0] != a {
		t.Fatalf("put all_runs = %v", put.AllRuns)
	}
	var got templateRulesOut
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, rulesURL, nil), &got)
	if len(got.AllRuns) != 1 || got.AllRuns[0] != a {
		t.Fatalf("get all_runs = %v", got.AllRuns)
	}

	notCovered := map[string]any{"rules": []map[string]any{{"on": "failure", "channels": []string{a}}}, "all_runs": []string{b}}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, notCovered); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("all_runs without a rule = %d", resp.StatusCode)
	}
	bad := map[string]any{"rules": rules, "all_runs": []string{"not-a-uuid"}}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, bad); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad all_runs id = %d", resp.StatusCode)
	}
}

// TestTemplateRulesPutWithoutAllRunsKeepsManual: omitting all_runs resets
// every row to manual.
func TestTemplateRulesPutWithoutAllRunsKeepsManual(t *testing.T) {
	f := newRunFixture(t, "tmpl-notify-manual")
	a := f.channel(t, "chan-a")
	rulesURL := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/job-templates/" + f.templateID.String() + "/notifications"
	rules := []map[string]any{{"on": "failure", "channels": []string{a}}}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, map[string]any{"rules": rules, "all_runs": []string{a}}); resp.StatusCode != http.StatusOK {
		t.Fatal(mustReadBody(t, resp))
	}
	raw := requestJSON(t, f.operatorC, http.MethodPut, rulesURL, map[string]any{"rules": rules})
	if raw.StatusCode != http.StatusOK {
		t.Fatal(mustReadBody(t, raw))
	}
	body := mustReadBody(t, raw)
	if !strings.Contains(body, `"all_runs":[]`) {
		t.Fatalf("body = %s, want all_runs []", body)
	}
	var n int
	if err := f.s.DB.Pool().QueryRow(context.Background(), `SELECT count(*) FROM template_notifications WHERE template_id = $1 AND runs <> 'manual'`, f.templateID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("non-manual rows = %d, %v", n, err)
	}
}
