package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestAlertRoutesClusterAlert (backlog 3.133a): a cluster alert lists
// without a host, named by its cluster, filtered by ?cluster=, and its
// detail says which node reports what.
func TestAlertRoutesClusterAlert(t *testing.T) {
	f := newAlertFixture(t, "alert-cluster")
	ctx := context.Background()
	cluster := uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.s.DB.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%.50s: %v", sql, err)
		}
	}
	exec(`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', 'sha256:x', 'lab')`, cluster, f.orgID)
	exec(`INSERT INTO virt_nodes (host_id, org_id, cluster_id, name, check_key, reported_at) VALUES ($1, $2, $3, 'pve1', 'proxmox', now())`, f.hostA, f.orgID, cluster)
	exec(`INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, last_value, evaluated_at)
		VALUES ($1, $2, 'proxmox', 'cluster', 'pve.quorate', 'crit', now(), 0, now())`, f.orgID, f.hostA)
	var id uuid.UUID
	if err := f.s.DB.Pool().QueryRow(ctx, `INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at, detail)
		VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', now(), 'crit', 'crit', now(), 'pve1: crit (0)') RETURNING id`, f.orgID, cluster).Scan(&id); err != nil {
		t.Fatal(err)
	}
	f.seedOpenAlert(t, f.hostB, tupleSubject(f.hostB, "cpu", "", "used_percent"), rules.StateWarn, time.Now().UTC())

	resp := requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL("?cluster="+cluster.String()), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var list struct {
		Alerts []map[string]any `json:"alerts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Alerts) != 1 {
		t.Fatalf("cluster list = %+v, want only the cluster alert", list.Alerts)
	}
	a := list.Alerts[0]
	if a["host_id"] != "" || a["cluster_id"] != cluster.String() || a["cluster_name"] != "lab" {
		t.Fatalf("cluster alert = %+v", a)
	}

	resp = requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL("/"+id.String()), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var got struct {
		Alert struct {
			Reporters []struct {
				Node   string   `json:"node"`
				HostID string   `json:"host_id"`
				State  string   `json:"state"`
				Value  *float64 `json:"value"`
			} `json:"reporters"`
		} `json:"alert"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	r := got.Alert.Reporters
	if len(r) != 1 || r[0].Node != "pve1" || r[0].HostID != f.hostA.String() || r[0].State != "crit" || r[0].Value == nil || *r[0].Value != 0 {
		t.Fatalf("reporters = %+v", r)
	}

	if resp := requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL("?cluster=nope"), nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a malformed cluster filter = %d, want 400", resp.StatusCode)
	}
}

// TestClusterRouteAndWindow: a route and a maintenance window can name a
// cluster through the API (backlog 3.133a).
func TestClusterRouteAndWindow(t *testing.T) {
	s := apitest.New(t)
	org, tok := s.OrgWithToken(t)
	ch := s.SeedChannel(t, org)
	cluster := uuid.New()
	if _, err := s.DB.Pool().Exec(context.Background(),
		`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', 'sha256:x', 'lab')`, cluster, org); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/orgs/" + org.String()
	route := s.Post(t, tok, base+"/alert-routes", map[string]any{
		"name": "lab", "enabled": true, "scope": "cluster", "scope_id": cluster.String(),
		"severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{ch.String()},
	})
	if route.Code != http.StatusCreated || !strings.Contains(route.Body.String(), `"scope":"cluster"`) ||
		!strings.Contains(route.Body.String(), cluster.String()) {
		t.Fatalf("cluster route = %d %s", route.Code, route.Body)
	}
	every := s.Post(t, tok, base+"/alert-routes", map[string]any{
		"name": "every cluster", "enabled": true, "scope": "clusters",
		"severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{ch.String()},
	})
	if every.Code != http.StatusCreated {
		t.Fatalf("every-cluster route = %d %s", every.Code, every.Body)
	}
	now := time.Now().UTC()
	win := s.Post(t, tok, base+"/maintenance-windows", map[string]any{
		"name": "lab upgrade", "target_kind": "cluster", "target_id": cluster.String(),
		"starts_at": now.Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339),
	})
	if win.Code != http.StatusCreated || !strings.Contains(win.Body.String(), `"target_name":"lab"`) {
		t.Fatalf("cluster window = %d %s", win.Code, win.Body)
	}
	// Fix round 1, M3: the calendar lists it as a cluster window.
	cal := s.Get(t, tok, base+"/calendar?from="+now.Add(-time.Hour).Format(time.RFC3339)+"&to="+now.Add(2*time.Hour).Format(time.RFC3339))
	if cal.Code != http.StatusOK || !strings.Contains(cal.Body.String(), `"target_kind":"cluster"`) {
		t.Fatalf("calendar = %d %s", cal.Code, cal.Body)
	}
}

// TestClusterSurfacesStayInTheirOrganization (fix round 1, M2): another
// organization's cluster filters to nothing, and a route or a window
// naming it is refused.
func TestClusterSurfacesStayInTheirOrganization(t *testing.T) {
	s := apitest.New(t)
	org, tok := s.OrgWithToken(t)
	other, _ := s.OrgWithToken(t)
	ch := s.SeedChannel(t, org)
	foreign := uuid.New()
	ctx := context.Background()
	if _, err := s.DB.Pool().Exec(ctx,
		`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', 'sha256:x', 'theirs')`, foreign, other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Pool().Exec(ctx, `INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', now(), 'crit', 'crit', now())`, other, foreign); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/orgs/" + org.String()
	list := s.Get(t, tok, base+"/alerts?cluster="+foreign.String())
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), foreign.String()) {
		t.Fatalf("list = %d %s, want no foreign alert", list.Code, list.Body)
	}
	route := s.Post(t, tok, base+"/alert-routes", map[string]any{
		"name": "theirs", "enabled": true, "scope": "cluster", "scope_id": foreign.String(),
		"severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{ch.String()},
	})
	if route.Code != http.StatusUnprocessableEntity && route.Code != http.StatusBadRequest {
		t.Fatalf("route naming a foreign cluster = %d %s, want 422 or 400", route.Code, route.Body)
	}
	now := time.Now().UTC()
	win := s.Post(t, tok, base+"/maintenance-windows", map[string]any{
		"name": "theirs", "target_kind": "cluster", "target_id": foreign.String(),
		"starts_at": now.Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339),
	})
	if win.Code != http.StatusUnprocessableEntity && win.Code != http.StatusBadRequest {
		t.Fatalf("window naming a foreign cluster = %d %s, want 422 or 400", win.Code, win.Body)
	}
}

// TestDeleteClusterRoute (fix round 2, R21): hosts.write deletes a cluster
// no node reports into, its alerts going with it; a reporting cluster is
// 409, another organization's 404, a viewer 403.
func TestDeleteClusterRoute(t *testing.T) {
	f := newAlertFixture(t, "cluster-delete")
	ctx := context.Background()
	cluster := uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.s.DB.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%.50s: %v", sql, err)
		}
	}
	exec(`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', 'sha256:x', 'lab')`, cluster, f.orgID)
	exec(`INSERT INTO virt_nodes (host_id, org_id, cluster_id, name, check_key, reported_at) VALUES ($1, $2, $3, 'pve1', 'proxmox', now())`, f.hostA, f.orgID, cluster)
	exec(`INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', now(), 'crit', 'crit', now())`, f.orgID, cluster)
	url := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/clusters/" + cluster.String()

	if resp := requestJSON(t, f.viewerC, http.MethodDelete, url, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer delete = %d, want 403", resp.StatusCode)
	}
	if resp := requestJSON(t, f.operatorC, http.MethodDelete, url, nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("delete while a node reports = %d %s, want 409", resp.StatusCode, mustReadBody(t, resp))
	}
	other := newAlertFixture(t, "cluster-delete-other")
	foreign := other.s.HTTP.URL + "/api/v1/orgs/" + other.orgSlug + "/clusters/" + cluster.String()
	exec(`DELETE FROM virt_nodes WHERE cluster_id = $1`, cluster)
	if resp := requestJSON(t, other.operatorC, http.MethodDelete, foreign, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("another organization's delete = %d, want 404", resp.StatusCode)
	}
	if resp := requestJSON(t, f.operatorC, http.MethodDelete, url, nil); resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var left int
	if err := f.s.DB.Pool().QueryRow(ctx, `SELECT count(*) FROM alerts WHERE cluster_id = $1`, cluster).Scan(&left); err != nil || left != 0 {
		t.Fatalf("alerts left = %d, %v", left, err)
	}
}
