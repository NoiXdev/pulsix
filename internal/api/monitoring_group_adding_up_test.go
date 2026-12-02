package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/rules"
)

// TestNestedGroupAddsUp (spec "Testing focus → Adding up", fix round 1
// I-4), through the real wiring: whatever is bound to a parent group
// reaches a host that is only in its child — a maintenance window and a
// silence mute its alerts, an alert route covers it, a status page group
// component counts it, and the fleet's group filter lists it.
func TestNestedGroupAddsUp(t *testing.T) {
	f := newChecksFixture(t, "addsup")
	base := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug
	parent := f.createGroup(t, map[string]any{"name": "customer a", "selector": ""})
	f.createGroup(t, map[string]any{"name": "db", "selector": "role=db", "parent_id": parent.ID, "membership_mode": "independent"})
	host := f.dbHost

	now := time.Now().UTC()
	window := func(name, reason string) string {
		t.Helper()
		body := map[string]any{
			"name": name, "target_kind": "monitoring_group", "target_id": parent.ID,
			"starts_at": now.Add(-time.Minute).Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339),
		}
		if reason != "" {
			body["reason"] = reason
		}
		resp := requestJSON(t, f.ownerC, http.MethodPost, base+"/maintenance-windows", body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, resp.StatusCode, mustReadBody(t, resp))
		}
		var out struct {
			Window struct {
				ID string `json:"id"`
			} `json:"window"`
		}
		decodeInto(t, resp, &out)
		return out.Window.ID
	}
	af := alertFixture{s: f.s, orgID: f.orgID, orgSlug: f.orgSlug, operatorC: f.operatorC, viewerC: f.viewerC, hostA: host, hostB: f.web}
	alert := af.seedOpenAlert(t, host, tupleSubject(host, "cpu", "", "used_percent"), rules.StateCrit, now)
	muteReason := func() string {
		t.Helper()
		resp := requestJSON(t, f.viewerC, http.MethodGet, af.alertsURL(""), nil)
		var list struct {
			Alerts []struct {
				ID         string `json:"id"`
				Muted      bool   `json:"muted"`
				MuteReason string `json:"mute_reason"`
			} `json:"alerts"`
		}
		decodeInto(t, resp, &list)
		for _, a := range list.Alerts {
			if a.ID == alert.String() && a.Muted {
				return a.MuteReason
			}
		}
		return ""
	}
	if got := muteReason(); got != "" {
		t.Fatalf("before any window the alert is muted by %q", got)
	}

	t.Run("a silence on the parent mutes the child's host", func(t *testing.T) {
		id := window("parent silence", "silence")
		if got := muteReason(); got != "silence" {
			t.Fatalf("mute reason = %q, want silence", got)
		}
		if resp := requestJSON(t, f.ownerC, http.MethodDelete, base+"/maintenance-windows/"+id, nil); resp.StatusCode >= 300 {
			t.Fatalf("delete silence = %d %s", resp.StatusCode, mustReadBody(t, resp))
		}
	})

	t.Run("a maintenance window on the parent mutes the child's host and a status component on the parent counts it", func(t *testing.T) {
		window("parent maintenance", "")
		if got := muteReason(); got != "maintenance" {
			t.Fatalf("mute reason = %q, want maintenance", got)
		}
		var page statusPageOut
		statusCall(t, f.ownerC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Customer A", "slug": "addsup"}, http.StatusCreated, &page)
		pageURL := f.statusPagesURL() + "/" + page.Page.ID
		var comp statusComponentOut
		statusCall(t, f.ownerC, http.MethodPost, pageURL+"/components", map[string]any{
			"display_name": "Customer A", "target": map[string]any{"kind": "group", "group_id": parent.ID},
		}, http.StatusCreated, &comp)
		var pv struct {
			Components []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"components"`
		}
		statusCall(t, f.viewerC, http.MethodGet, pageURL+"/preview", nil, http.StatusOK, &pv)
		// The parent's only server is the child's host, and it is under
		// the parent's maintenance window; without nesting the component
		// would have no member and read no_data.
		if len(pv.Components) != 1 || pv.Components[0].State != "maintenance" {
			t.Fatalf("preview = %+v, want the parent's component in maintenance", pv)
		}
	})

	t.Run("an alert route on the parent covers the child's host", func(t *testing.T) {
		ch := f.s.SeedChannel(t, f.orgID)
		resp := requestJSON(t, f.ownerC, http.MethodPost, base+"/alert-routes", map[string]any{
			"name": "customer a pager", "enabled": true, "scope": "monitoring_group", "scope_id": parent.ID,
			"severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{ch.String()},
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create route = %d %s", resp.StatusCode, mustReadBody(t, resp))
		}
		resp = requestJSON(t, f.ownerC, http.MethodGet, base+"/hosts/"+host.String()+"/alert-routes", nil)
		if body := mustReadBody(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(body, "customer a pager") {
			t.Fatalf("host routes = %d %s, want the parent's route", resp.StatusCode, body)
		}
		resp = requestJSON(t, f.ownerC, http.MethodGet, base+"/hosts/"+f.web.String()+"/alert-routes", nil)
		if body := mustReadBody(t, resp); strings.Contains(body, "customer a pager") {
			t.Fatalf("a host outside the tree is covered by the parent's route: %s", body)
		}
	})

	t.Run("the fleet filter by the parent lists the child's host", func(t *testing.T) {
		body := f.fleet(t, f.viewerC, "group="+parent.ID)
		if len(body.Hosts) != 1 || body.Hosts[0].HostID != host.String() {
			t.Fatalf("fleet by the parent = %+v, want only the child's host", body.Hosts)
		}
	})
}
