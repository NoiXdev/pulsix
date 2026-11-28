package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
)

// membersOut is GET /monitoring-groups/{id}/members' and the preview's
// body.
type membersOut struct {
	Count int `json:"count"`
	Hosts []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Monitored bool   `json:"monitored"`
		Source    string `json:"source"`
	} `json:"hosts"`
}

func (m membersOut) sources() map[string]string {
	out := map[string]string{}
	for _, h := range m.Hosts {
		out[h.ID] = h.Source
	}
	return out
}

func (f checksFixture) memberURL(group string, host uuid.UUID) string {
	return f.groupsURL() + "/" + group + "/members/" + host.String()
}

func (f checksFixture) members(t *testing.T, c *http.Client, group string) membersOut {
	t.Helper()
	resp := requestJSON(t, c, http.MethodGet, f.groupsURL()+"/"+group+"/members", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("members = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var out membersOut
	decodeInto(t, resp, &out)
	return out
}

func (f checksFixture) setMember(t *testing.T, group string, host uuid.UUID, mode string, want int) {
	t.Helper()
	resp := requestJSON(t, f.operatorC, http.MethodPut, f.memberURL(group, host), map[string]any{"mode": mode})
	if body := mustReadBody(t, resp); resp.StatusCode != want {
		t.Fatalf("PUT %s %s = %d %s, want %d", host, mode, resp.StatusCode, body, want)
	}
}

func sameSources(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// TestMonitoringGroupMembers (backlog 4.1) through the API and the real
// wiring: a host added to a group gets the group's checks and is in the
// fleet's group filter, an excluded host loses both, the members list and
// the editor's preview say why each host is listed, a viewer reads and
// cannot write, and every write is audited and pushes the host it
// changes.
func TestMonitoringGroupMembers(t *testing.T) {
	f := newChecksFixture(t, "members")
	g := f.createGroup(t, map[string]any{"name": "web tier", "selector": "role=web"})
	f.createCheck(t, f.operatorC, map[string]any{
		"key": "nginx", "plugin": "cpu", "interval_seconds": 60, "binding_kind": "group", "group_id": g.ID,
	})
	web, dbHost := f.web.String(), f.dbHost.String()

	if got := f.members(t, f.viewerC, g.ID); got.Count != 1 || !sameSources(got.sources(), map[string]string{web: "selector"}) {
		t.Fatalf("members = %+v, want web-1 via selector", got)
	}

	if resp := requestJSON(t, f.viewerC, http.MethodPut, f.memberURL(g.ID, f.dbHost), map[string]any{"mode": "added"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer PUT = %d, want 403", resp.StatusCode)
	}

	f.s.Push.Reset()
	f.setMember(t, g.ID, f.dbHost, "added", http.StatusOK)
	if pushes := f.s.Push.Pushes(); len(pushes) != 1 || pushes[0].HostID != f.dbHost {
		t.Fatalf("adding db-1 pushed %+v, want db-1 alone", pushes)
	}
	// Adding db-1 again changes nothing: no push, and (below) no audit entry.
	f.s.Push.Reset()
	f.setMember(t, g.ID, f.dbHost, "added", http.StatusOK)
	if pushes := f.s.Push.Pushes(); len(pushes) != 0 {
		t.Fatalf("re-adding db-1 pushed %+v, want nothing", pushes)
	}
	f.setMember(t, g.ID, f.web, "excluded", http.StatusOK)

	got := f.members(t, f.viewerC, g.ID)
	if got.Count != 1 || !sameSources(got.sources(), map[string]string{web: "excluded", dbHost: "added"}) {
		t.Fatalf("members = %+v, want web-1 excluded and db-1 added", got)
	}
	if _, ok := f.hostChecks(t, f.viewerC, f.dbHost).find("nginx"); !ok {
		t.Fatal("the added host does not get the group's check")
	}
	if _, ok := f.hostChecks(t, f.viewerC, f.web).find("nginx"); ok {
		t.Fatal("the excluded host still gets the group's check")
	}
	if ids := f.fleet(t, f.viewerC, "group="+g.ID).hostIDs(); !equalStrings(ids, []string{dbHost}) {
		t.Fatalf("fleet group filter = %v, want only db-1", ids)
	}

	// The editor's preview of a typed selector applies the saved entries;
	// without the group it is the selector alone.
	resp := postJSON(t, f.viewerC, f.groupsURL()+"/preview", map[string]any{"selector": "role in (web, db)", "group_id": g.ID})
	var preview membersOut
	decodeInto(t, resp, &preview)
	if preview.Count != 1 || !sameSources(preview.sources(), map[string]string{web: "excluded", dbHost: "added"}) {
		t.Fatalf("preview with the group = %+v", preview)
	}
	resp = postJSON(t, f.viewerC, f.groupsURL()+"/preview", map[string]any{"selector": "role in (web, db)"})
	decodeInto(t, resp, &preview)
	if preview.Count != 2 || !sameSources(preview.sources(), map[string]string{web: "selector", dbHost: "selector"}) {
		t.Fatalf("preview without the group = %+v", preview)
	}

	// Removing the exclusion hands web-1 back to the selector.
	if resp := requestJSON(t, f.operatorC, http.MethodDelete, f.memberURL(g.ID, f.web), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	if resp := requestJSON(t, f.operatorC, http.MethodDelete, f.memberURL(g.ID, f.web), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second DELETE = %d, want 404", resp.StatusCode)
	}
	if got := f.members(t, f.viewerC, g.ID); got.Count != 2 || got.sources()[web] != "selector" {
		t.Fatalf("members after removing the exclusion = %+v", got)
	}

	// An unmonitored host can be added; the list says it is not monitored.
	f.setMember(t, g.ID, f.cold, "added", http.StatusOK)
	for _, h := range f.members(t, f.viewerC, g.ID).Hosts {
		if h.ID == f.cold.String() && (h.Monitored || h.Source != "added") {
			t.Fatalf("cold-1 = %+v", h)
		}
	}

	f.setMember(t, g.ID, f.web, "both", http.StatusUnprocessableEntity)
	f.setMember(t, g.ID, uuid.Must(uuid.NewV7()), "added", http.StatusNotFound)
	f.setMember(t, uuid.Must(uuid.NewV7()).String(), f.web, "added", http.StatusNotFound)

	actions := f.auditActionsFor(t, "monitoring_group", g.ID)
	if actions["PUT setMonitoringGroupMember"] != 3 || actions["DELETE removeMonitoringGroupMember"] != 1 {
		t.Fatalf("audit trail = %+v, want 3 sets and 1 removal", actions)
	}
	if !f.activityHas(t, `added host "db-1" to monitoring group "web tier"`) || !f.activityHas(t, `excluded host "web-1" from monitoring group "web tier"`) {
		t.Fatal("the audit summaries do not name the host and the group")
	}
}

// activityHas reports whether some activity entry's summary is exactly s.
func (f checksFixture) activityHas(t *testing.T, s string) bool {
	t.Helper()
	resp := requestJSON(t, f.ownerC, http.MethodGet, f.activityURL(), nil)
	for _, ev := range decodeActivity(t, resp).Items {
		if ev.Summary == s {
			return true
		}
	}
	return false
}

// TestMonitoringGroupManualOnly (R2): a group without a selector is saved,
// matches no host, and its added hosts are its members.
func TestMonitoringGroupManualOnly(t *testing.T) {
	f := newChecksFixture(t, "members-manual")
	g := f.createGroup(t, map[string]any{"name": "pets", "selector": ""})
	if !f.activityHas(t, `created monitoring group "pets" (manual members only)`) {
		t.Fatal("the audit summary of a group without a selector does not say it has manual members only")
	}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, f.groupsURL()+"/"+g.ID, map[string]any{"name": "pets", "selector": "", "priority": 2}); resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d", resp.StatusCode)
	}
	if !f.activityHas(t, `updated monitoring group "pets" (manual members only, priority 2)`) {
		t.Fatal("the update's audit summary does not say it has manual members only")
	}
	if got := f.members(t, f.viewerC, g.ID); got.Count != 0 || len(got.Hosts) != 0 {
		t.Fatalf("members of an empty selector = %+v, want none", got)
	}
	f.setMember(t, g.ID, f.dbHost, "added", http.StatusOK)
	if ids := f.fleet(t, f.viewerC, "group="+g.ID).hostIDs(); !equalStrings(ids, []string{f.dbHost.String()}) {
		t.Fatalf("fleet group filter = %v, want only db-1", ids)
	}
	resp := postJSON(t, f.viewerC, f.groupsURL()+"/preview", map[string]any{"selector": "", "group_id": g.ID})
	var preview membersOut
	decodeInto(t, resp, &preview)
	if preview.Count != 1 {
		t.Fatalf("preview of the empty selector with the group = %+v, want db-1", preview)
	}
}

// TestMonitoringGroupMembersCrossOrg: a host or group of another
// organization is 404 and writes nothing.
func TestMonitoringGroupMembersCrossOrg(t *testing.T) {
	f := newChecksFixture(t, "members-cross")
	g := f.createGroup(t, map[string]any{"name": "web tier", "selector": "role=web"})
	owner := f.s.SeedUser("members-cross-other@example.test", "correct horse battery")
	other := f.s.SeedOrg("members-cross-other", owner)
	scoped := db.WithOrgScope(context.Background(), other)
	zones, err := f.s.Deps.Hosts.ListZones(scoped, other)
	if err != nil || len(zones) == 0 {
		t.Fatalf("zones: %v", err)
	}
	foreign := seedCheckHost(t, f.s, scoped, other, zones[0].ID, "foreign-1", "10.9.0.1", true, "web")
	f.setMember(t, g.ID, foreign, "added", http.StatusNotFound)
	if got := f.members(t, f.viewerC, g.ID); len(got.Hosts) != 1 {
		t.Fatalf("members = %+v, want web-1 alone", got)
	}
	if resp := requestJSON(t, f.stranger, http.MethodGet, f.groupsURL()+"/"+g.ID+"/members", nil); resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a stranger reads the members: %d", resp.StatusCode)
	}
}

// TestMonitoringGroupMembersRouteAlerts: an alert route scoped to a group
// applies to an added host and stops applying once the host is excluded —
// routing reads the same membership as the checks.
func TestMonitoringGroupMembersRouteAlerts(t *testing.T) {
	f := newChecksFixture(t, "members-routes")
	g := f.createGroup(t, map[string]any{"name": "pets", "selector": ""})
	f.setMember(t, g.ID, f.dbHost, "added", http.StatusOK)
	ch := f.s.SeedChannel(t, f.orgID)
	resp := postJSON(t, f.ownerC, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+"/alert-routes", map[string]any{
		"name": "pets-pager", "enabled": true, "scope": "monitoring_group", "scope_id": g.ID,
		"severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{ch.String()},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create route = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	hostRoutes := func() string {
		t.Helper()
		resp := requestJSON(t, f.ownerC, http.MethodGet, f.hostURL(f.dbHost)+"/alert-routes", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("host routes = %d", resp.StatusCode)
		}
		return mustReadBody(t, resp)
	}
	if !strings.Contains(hostRoutes(), "pets-pager") {
		t.Fatal("the group's route does not apply to the added host")
	}
	f.setMember(t, g.ID, f.dbHost, "excluded", http.StatusOK)
	if strings.Contains(hostRoutes(), "pets-pager") {
		t.Fatal("the group's route still applies to the excluded host")
	}
}

// find reports the effective check with key, if the host has one.
func (b hostChecksBody) find(key string) (hostCheck, bool) {
	for _, c := range b.Checks {
		if c.Key == key {
			return c, true
		}
	}
	return hostCheck{}, false
}
