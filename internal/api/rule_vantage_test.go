package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/rules"
)

func vantageRuleBody(vantage string) map[string]any {
	body := map[string]any{
		"name": "slow from a location", "scope": "org", "metric": "http.response_ms", "severity": "warn",
		"mode": "form", "form": map[string]any{"metric": "http.response_ms", "op": ">", "value": 500},
		"per_vantage": true,
	}
	if vantage != "" {
		body["vantage"] = vantage
	}
	return body
}

type vantageRuleDTO struct {
	ID          string `json:"id"`
	PerVantage  bool   `json:"per_vantage"`
	Vantage     string `json:"vantage"`
	VantageName string `json:"vantage_name"`
}

// TestRulesPerVantageRoundTrip (backlog 3.77, R10): per_vantage and the
// vantage filter round-trip; an agent's vantage reads back with its host
// name in the list and on a single rule; a refused combination answers
// 422 with the service's own message.
func TestRulesPerVantageRoundTrip(t *testing.T) {
	f := newRulesFixture(t, "rules-per-vantage")
	resp := postJSON(t, f.operatorC, f.rulesURL(), vantageRuleBody(f.host.String()))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var created struct {
		Rule vantageRuleDTO `json:"rule"`
	}
	decodeInto(t, resp, &created)
	if !created.Rule.PerVantage || created.Rule.Vantage != f.host.String() || created.Rule.VantageName != "web-1" {
		t.Fatalf("created = %+v, want per_vantage from web-1", created.Rule)
	}
	var list struct {
		Rules []vantageRuleDTO `json:"rules"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.rulesURL(), nil), &list)
	listed := false
	for _, r := range list.Rules {
		if r.ID == created.Rule.ID {
			listed = r.VantageName == "web-1" && r.PerVantage
		}
	}
	if !listed {
		t.Fatalf("list = %+v, want the rule with its vantage's name", list.Rules)
	}

	resp = requestJSON(t, f.operatorC, http.MethodPut, f.rulesURL()+"/"+created.Rule.ID, vantageRuleBody(rules.VantageManager))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var updated struct {
		Rule vantageRuleDTO `json:"rule"`
	}
	decodeInto(t, resp, &updated)
	if updated.Rule.Vantage != "manager" || updated.Rule.VantageName != "" {
		t.Fatalf("updated = %+v, want the manager without a name", updated.Rule)
	}

	bad := vantageRuleBody("")
	bad["metric"], bad["form"] = "cpu.used_pct", map[string]any{"metric": "cpu.used_pct", "op": ">", "value": 90}
	resp = postJSON(t, f.operatorC, f.rulesURL(), bad)
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "per_vantage") {
		t.Fatalf("an agent metric per vantage = %d %s, want 422 naming per_vantage", resp.StatusCode, body)
	}
}

// TestRuleMetricsMarkVantageCapable: the catalogue says which metrics a
// rule may judge per vantage point.
func TestRuleMetricsMarkVantageCapable(t *testing.T) {
	f := newRulesFixture(t, "rules-metrics-vantage")
	var out struct {
		Metrics []struct {
			Name       string `json:"name"`
			PerVantage bool   `json:"per_vantage"`
		} `json:"metrics"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.rulesURL()+"/metrics", nil), &out)
	got := map[string]bool{}
	for _, m := range out.Metrics {
		got[m.Name] = m.PerVantage
	}
	for name, want := range map[string]bool{"http.response_ms": true, "icmp.loss_pct": true, "snmp.response_ms": false, "cpu.used_pct": false} {
		if v, ok := got[name]; !ok || v != want {
			t.Errorf("%s per_vantage = %v (listed %v), want %v", name, v, ok, want)
		}
	}
}

// TestAlertsCarryTheVantage: an alert a per-vantage rule raised names its
// vantage and the agent host's current name in the list and the detail.
func TestAlertsCarryTheVantage(t *testing.T) {
	f := newAlertFixture(t, "alerts-vantage")
	sub := tupleSubject(f.hostA, "web", "", "http.response_ms")
	sub.Vantage = f.hostB.String()
	id := f.seedOpenAlert(t, f.hostA, sub, rules.StateWarn, time.Now().UTC().Add(-time.Minute))

	var list struct {
		Alerts []struct {
			ID          string `json:"id"`
			Vantage     string `json:"vantage"`
			VantageName string `json:"vantage_name"`
		} `json:"alerts"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL(""), nil), &list)
	if len(list.Alerts) != 1 || list.Alerts[0].Vantage != f.hostB.String() || list.Alerts[0].VantageName != "web-2" {
		t.Fatalf("alerts = %+v, want the vantage web-2", list.Alerts)
	}
	resp := requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL("/"+id.String()), nil)
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"vantage_name":"web-2"`) {
		t.Fatalf("detail = %d %s, want the vantage's name", resp.StatusCode, body)
	}
}

// TestEffectiveRulesLeaveOutPerVantageRules (backlog 3.77 fix round 1,
// finding 1, R10): the host's effective rules are the combined values'
// rules. A per-vantage item rule naming a vantage is not listed — neither
// on the combined value nor as an item the host no longer reports.
func TestEffectiveRulesLeaveOutPerVantageRules(t *testing.T) {
	f := newRulesFixture(t, "rules-effective-vantage")
	body := vantageRuleBody(rules.VantageManager)
	body["scope"], body["host_id"], body["item"] = "item", f.host.String(), "home"
	resp := postJSON(t, f.operatorC, f.rulesURL(), body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var created struct {
		Rule vantageRuleDTO `json:"rule"`
	}
	decodeInto(t, resp, &created)

	resp = requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.host)+"/effective-rules", nil)
	if text := mustReadBody(t, resp); resp.StatusCode != http.StatusOK || strings.Contains(text, created.Rule.ID) {
		t.Fatalf("effective-rules = %d %s, want no entry of the per-vantage rule %s", resp.StatusCode, text, created.Rule.ID)
	}
}

// TestRuleVantageMustBeAHostOfTheOrganization (backlog 3.77 fix round 1,
// finding 2): a rule naming another organization's host, or no host at
// all, as its vantage is refused with 422 on create and update and never
// reaches its name; an alert carrying such a vantage (written before the
// check) reads no name either.
func TestRuleVantageMustBeAHostOfTheOrganization(t *testing.T) {
	f := newRulesFixture(t, "rules-vantage-org")
	otherOwner := f.s.SeedUser("rules-vantage-org-other@example.test", "correct horse battery")
	other := f.s.SeedOrg("rules-vantage-org-other", otherOwner)
	foreign := f.s.SeedHost(t, other)

	for _, id := range []string{foreign.String(), "0198f0a2-0000-7000-8000-000000000001"} {
		resp := postJSON(t, f.operatorC, f.rulesURL(), vantageRuleBody(id))
		if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "vantage") || strings.Contains(body, foreign.String()+`","vantage_name`) {
			t.Fatalf("create naming %s = %d %s, want 422 naming the vantage", id, resp.StatusCode, body)
		}
	}
	resp := postJSON(t, f.operatorC, f.rulesURL(), vantageRuleBody(""))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var created struct {
		Rule vantageRuleDTO `json:"rule"`
	}
	decodeInto(t, resp, &created)
	resp = requestJSON(t, f.operatorC, http.MethodPut, f.rulesURL()+"/"+created.Rule.ID, vantageRuleBody(foreign.String()))
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("update naming a foreign host = %d %s, want 422", resp.StatusCode, body)
	}

	// An alert whose vantage is another organization's host never reads
	// that host's name (the name join is org-scoped).
	af := alertFixture{s: f.s, orgID: f.orgID, orgSlug: f.orgSlug, viewerC: f.viewerC}
	sub := tupleSubject(f.host, "web", "", "http.response_ms")
	sub.Vantage = foreign.String()
	af.seedOpenAlert(t, f.host, sub, rules.StateWarn, time.Now().UTC().Add(-time.Minute))
	resp = requestJSON(t, f.viewerC, http.MethodGet, af.alertsURL(""), nil)
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusOK || strings.Contains(body, "vantage_name") || !strings.Contains(body, foreign.String()) {
		t.Fatalf("alerts = %d %s, want the foreign vantage without a name", resp.StatusCode, body)
	}
}
