package api_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
)

// treeGroupDTO is a group's answer with its place in the tree.
type treeGroupDTO struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	ParentID       *string  `json:"parent_id"`
	MembershipMode string   `json:"membership_mode"`
	Depth          int      `json:"depth"`
	Path           []string `json:"path"`
	MemberCount    int      `json:"member_count"`
	DirectCount    int      `json:"direct_count"`
}

func (f checksFixture) treeGroups(t *testing.T, url string) map[string]treeGroupDTO {
	t.Helper()
	resp := requestJSON(t, f.viewerC, http.MethodGet, url, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d %s", url, resp.StatusCode, mustReadBody(t, resp))
	}
	var out struct {
		Groups []treeGroupDTO `json:"groups"`
	}
	decodeInto(t, resp, &out)
	byName := map[string]treeGroupDTO{}
	for _, g := range out.Groups {
		byName[g.Name] = g
	}
	return byName
}

// TestMonitoringGroupTreeAPI (backlog 4.1a): a child group is created under
// a parent, reads back its place and counts, the service refuses a cycle,
// a foreign parent and a mode without a parent with 400, the host page's
// card lists the host's groups with paths, and deleting the parent moves
// the child up.
func TestMonitoringGroupTreeAPI(t *testing.T) {
	f := newChecksFixture(t, "grouptree")
	folder := f.createGroup(t, map[string]any{"name": "customer a", "selector": ""})
	web := f.createGroup(t, map[string]any{"name": "web", "selector": "role=web", "parent_id": folder.ID, "membership_mode": "independent"})
	f.createGroup(t, map[string]any{"name": "db", "selector": "role=db", "parent_id": folder.ID})

	groups := f.treeGroups(t, f.groupsURL())
	if g := groups["web"]; g.ParentID == nil || *g.ParentID != folder.ID || g.Depth != 2 || !slices.Equal(g.Path, []string{"customer a"}) || g.MembershipMode != "independent" || g.MemberCount != 1 {
		t.Fatalf("web = %+v", g)
	}
	// A within_parent child of a folder is empty (the folder has no direct
	// members); the folder counts its independent child's host.
	if g := groups["db"]; g.MembershipMode != "within_parent" || g.MemberCount != 0 {
		t.Fatalf("db = %+v", g)
	}
	if g := groups["customer a"]; g.Depth != 1 || len(g.Path) != 0 || g.MemberCount != 1 || g.DirectCount != 0 || g.ParentID != nil {
		t.Fatalf("folder = %+v", g)
	}

	for name, body := range map[string]map[string]any{
		"cycle":           {"name": "customer a", "selector": "", "parent_id": web.ID},
		"mode, no parent": {"name": "customer a", "selector": "", "membership_mode": "independent"},
		"unknown parent":  {"name": "customer a", "selector": "", "parent_id": "0194b4f6-0000-7000-8000-000000000000"},
	} {
		resp := requestJSON(t, f.operatorC, http.MethodPut, f.groupsURL()+"/"+folder.ID, body)
		if b := mustReadBody(t, resp); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, resp.StatusCode, b)
		}
	}

	// The members answer says where the folder's host comes from.
	members := f.members(t, f.viewerC, folder.ID)
	if members.Count != 1 || len(members.Hosts) != 1 || members.Hosts[0].Source != "child" {
		t.Fatalf("folder members = %+v, want web-1 via web", members)
	}
	raw := requestJSON(t, f.viewerC, http.MethodGet, f.groupsURL()+"/"+folder.ID+"/members", nil)
	if body := mustReadBody(t, raw); !strings.Contains(body, `"via":{"id":"`+web.ID+`","name":"web"}`) {
		t.Fatalf("members body %s does not name the child", body)
	}

	// The editor's preview of a new child under the folder, within it:
	// nothing, the folder has no direct members.
	resp := postJSON(t, f.viewerC, f.groupsURL()+"/preview", map[string]any{"selector": "role=web", "parent_id": folder.ID, "membership_mode": "within_parent"})
	var preview membersOut
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	decodeInto(t, resp, &preview)
	if preview.Count != 0 {
		t.Fatalf("preview under a folder = %+v, want empty", preview)
	}

	// The host page's card: the host's groups, ancestors included.
	hostGroups := f.treeGroups(t, f.hostURL(f.web)+"/monitoring-groups")
	if len(hostGroups) != 2 || hostGroups["web"].Depth != 2 || hostGroups["customer a"].Depth != 1 {
		t.Fatalf("host groups = %+v, want customer a and web", hostGroups)
	}

	// Deleting the folder moves its children to the top level.
	if resp := requestJSON(t, f.operatorC, http.MethodDelete, f.groupsURL()+"/"+folder.ID, nil); resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	groups = f.treeGroups(t, f.groupsURL())
	if g := groups["web"]; g.ParentID != nil || g.Depth != 1 || g.MembershipMode != "" {
		t.Fatalf("web after the folder's delete = %+v, want top level", g)
	}
}

// TestHostChecksDefinitionOrigin (backlog 4.1b): a child's definition
// overrides its parent's for the same key, the host checks answer names
// the source path and what it overrode, and two unrelated groups of equal
// priority with different definitions are a conflict.
func TestHostChecksDefinitionOrigin(t *testing.T) {
	f := newChecksFixture(t, "grouporigin")
	linux := f.createGroup(t, map[string]any{"name": "linux", "selector": "role=web", "priority": 10})
	build := f.createGroup(t, map[string]any{"name": "build", "selector": "role=web", "parent_id": linux.ID})
	parentDef := f.createCheck(t, f.operatorC, map[string]any{"key": "cpu", "plugin": "cpu", "interval_seconds": 60, "binding_kind": "group", "group_id": linux.ID})
	childDef := f.createCheck(t, f.operatorC, map[string]any{"key": "cpu", "plugin": "cpu", "interval_seconds": 120, "binding_kind": "group", "group_id": build.ID})

	resp := requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.web)+"/checks", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("checks = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var out struct {
		Checks []struct {
			DefinitionID string   `json:"definition_id"`
			Key          string   `json:"key"`
			SourcePath   []string `json:"source_path"`
			Overrides    []struct {
				DefinitionID string   `json:"definition_id"`
				GroupPath    []string `json:"group_path"`
			} `json:"overrides"`
			Conflict []struct {
				DefinitionID string `json:"definition_id"`
			} `json:"conflict"`
		} `json:"checks"`
	}
	decodeInto(t, resp, &out)
	var found bool
	for _, c := range out.Checks {
		if c.Key != "cpu" {
			continue
		}
		found = true
		if c.DefinitionID != childDef.ID || !slices.Equal(c.SourcePath, []string{"linux", "build"}) {
			t.Fatalf("cpu = %+v, want the child's definition at linux / build", c)
		}
		if len(c.Overrides) != 1 || c.Overrides[0].DefinitionID != parentDef.ID || !slices.Equal(c.Overrides[0].GroupPath, []string{"linux"}) {
			t.Fatalf("overrides = %+v, want the parent's", c.Overrides)
		}
		if len(c.Conflict) != 0 {
			t.Fatalf("conflict = %+v, want none", c.Conflict)
		}
	}
	if !found {
		t.Fatalf("no cpu check in %+v", out.Checks)
	}

	// Two unrelated groups of equal priority defining "mem" differently.
	a := f.createGroup(t, map[string]any{"name": "a", "selector": "role=web"})
	b := f.createGroup(t, map[string]any{"name": "b", "selector": "role=web"})
	f.createCheck(t, f.operatorC, map[string]any{"key": "mem", "plugin": "memory", "interval_seconds": 60, "binding_kind": "group", "group_id": a.ID})
	f.createCheck(t, f.operatorC, map[string]any{"key": "mem", "plugin": "memory", "interval_seconds": 300, "binding_kind": "group", "group_id": b.ID})
	resp = requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.web)+"/checks", nil)
	decodeInto(t, resp, &out)
	for _, c := range out.Checks {
		if c.Key == "mem" && len(c.Conflict) != 2 {
			t.Fatalf("mem conflict = %+v, want both groups", c.Conflict)
		}
	}
}

// TestEffectiveRulesConflictAndOverrides (backlog 4.1b): a child group's
// rule overrides its parent's with the origin path named; a disabled rule
// in the child switches the parent's off; two unrelated groups of equal
// priority with different rules are a conflict, and the rule's conflict
// route names the host.
func TestEffectiveRulesConflictAndOverrides(t *testing.T) {
	f := newRulesFixture(t, "ruletree")
	scoped := db.WithOrgScope(context.Background(), f.orgID)
	if _, err := f.s.Checks.RecordObservations(scoped, f.orgID, []checks.Observation{
		{HostID: f.host, CheckKey: "cpu", Metric: "cpu.load1", At: time.Now(), Value: floatPtr(8)},
		{HostID: f.host, CheckKey: "cpu", Metric: "cpu.load5", At: time.Now(), Value: floatPtr(8)},
	}); err != nil {
		t.Fatal(err)
	}
	group := func(body map[string]any) string {
		resp := postJSON(t, f.operatorC, f.groupsURL(), body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create group = %d %s", resp.StatusCode, mustReadBody(t, resp))
		}
		var out struct {
			Group struct {
				ID string `json:"id"`
			} `json:"group"`
		}
		decodeInto(t, resp, &out)
		return out.Group.ID
	}
	rule := func(name, groupID, metric string, value float64, enabled bool) ruleDTO {
		return f.createRule(t, f.operatorC, map[string]any{
			"name": name, "scope": "group", "group_id": groupID, "metric": metric, "severity": "warn", "mode": "form", "enabled": enabled,
			"form": map[string]any{"metric": metric, "op": ">", "value": value},
		})
	}
	linux := group(map[string]any{"name": "linux", "selector": "role=web", "priority": 10})
	build := group(map[string]any{"name": "build", "selector": "", "parent_id": linux})
	// The child holds the host by hand.
	if resp := requestJSON(t, f.operatorC, http.MethodPut, f.groupsURL()+"/"+build+"/members/"+f.host.String(), map[string]any{"mode": "added"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("add member = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	parentRule := rule("parent load", linux, "cpu.load1", 5, true)
	childRule := rule("child load", build, "cpu.load1", 9, true)
	rule("parent load5", linux, "cpu.load5", 5, true)
	offRule := rule("child load5 off", build, "cpu.load5", 5, false)

	type ref struct {
		RuleID    string   `json:"rule_id"`
		GroupPath []string `json:"group_path"`
	}
	var out struct {
		Effective []struct {
			Metric        string   `json:"metric"`
			Severity      string   `json:"severity"`
			Winner        ruleDTO  `json:"winner"`
			OriginPath    []string `json:"origin_path"`
			Overrides     []ref    `json:"overrides"`
			Conflict      []ref    `json:"conflict"`
			SwitchedOffBy []ref    `json:"switched_off_by"`
		} `json:"effective"`
		SwitchedOff []struct {
			Metric  string `json:"metric"`
			By      []ref  `json:"by"`
			Blocked []ref  `json:"blocked"`
		} `json:"switched_off"`
	}
	resp := requestJSON(t, f.viewerC, http.MethodGet, f.hostURL(f.host)+"/effective-rules", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("effective-rules = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	decodeInto(t, resp, &out)
	var load1 bool
	for _, e := range out.Effective {
		if e.Metric == "cpu.load1" && e.Severity == "warn" {
			load1 = true
			if e.Winner.ID != childRule.ID || !slices.Equal(e.OriginPath, []string{"linux", "build"}) || len(e.Overrides) != 1 || e.Overrides[0].RuleID != parentRule.ID {
				t.Fatalf("load1 = %+v", e)
			}
		}
		if e.Metric == "cpu.load5" && e.Severity == "warn" && e.Winner.Scope == "group" {
			t.Fatalf("load5 = %+v, want the group layer switched off", e)
		}
	}
	if !load1 {
		t.Fatalf("no cpu.load1 entry in %+v", out.Effective)
	}
	// The child's disabled rule switches load5 off for its hosts — the
	// parent's rule and any organization rule alike (pre-review ruling 1).
	var off bool
	for _, o := range out.SwitchedOff {
		if o.Metric == "cpu.load5" && len(o.By) == 1 && o.By[0].RuleID == offRule.ID {
			off = true
		}
	}
	if !off {
		t.Fatalf("load5 not switched off by the child's rule: %+v / %+v", out.Effective, out.SwitchedOff)
	}
	for _, e := range out.Effective {
		if e.Metric == "cpu.load5" && e.Severity == "warn" {
			t.Fatalf("load5 = %+v, want no rule deciding it", e)
		}
	}

	// A conflict between two unrelated groups of equal priority.
	a := group(map[string]any{"name": "a", "selector": "role=web"})
	b := group(map[string]any{"name": "b", "selector": "role=web"})
	ra := rule("a load15", a, "cpu.load15", 1, true)
	rule("b load15", b, "cpu.load15", 2, true)
	resp = requestJSON(t, f.viewerC, http.MethodGet, f.rulesURL()+"/"+ra.ID+"/conflicts", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("conflicts = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var conflicts struct {
		Hosts []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			With []ref  `json:"with"`
		} `json:"hosts"`
	}
	decodeInto(t, resp, &conflicts)
	if len(conflicts.Hosts) != 1 || conflicts.Hosts[0].ID != f.host.String() || len(conflicts.Hosts[0].With) != 2 {
		t.Fatalf("conflicts = %+v, want the host with both rules", conflicts)
	}
	// A rule its descendant overrides ties with nothing.
	resp = requestJSON(t, f.viewerC, http.MethodGet, f.rulesURL()+"/"+parentRule.ID+"/conflicts", nil)
	decodeInto(t, resp, &conflicts)
	if len(conflicts.Hosts) != 0 {
		t.Fatalf("parent rule conflicts = %+v, want none", conflicts)
	}
}

// TestMonitoringGroupUpdateKeepsAnOmittedParent (pre-review ruling 2): an
// update that leaves parent_id and membership_mode out keeps them, as an
// older client or script sends it; an explicit null moves the group to
// the top level.
func TestMonitoringGroupUpdateKeepsAnOmittedParent(t *testing.T) {
	f := newChecksFixture(t, "groupkeep")
	parent := f.createGroup(t, map[string]any{"name": "parent", "selector": ""})
	child := f.createGroup(t, map[string]any{"name": "child", "selector": "role=web", "parent_id": parent.ID, "membership_mode": "independent"})
	put := func(body map[string]any) {
		t.Helper()
		resp := requestJSON(t, f.operatorC, http.MethodPut, f.groupsURL()+"/"+child.ID, body)
		if b := mustReadBody(t, resp); resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %v = %d %s", body, resp.StatusCode, b)
		}
	}
	put(map[string]any{"name": "child", "selector": "role=db", "priority": 2})
	g := f.treeGroups(t, f.groupsURL())["child"]
	if g.ParentID == nil || *g.ParentID != parent.ID || g.MembershipMode != "independent" {
		t.Fatalf("after an update without the place = %+v, want it kept", g)
	}
	put(map[string]any{"name": "child", "selector": "role=db", "membership_mode": nil})
	if g := f.treeGroups(t, f.groupsURL())["child"]; g.MembershipMode != "within_parent" || g.ParentID == nil {
		t.Fatalf("after a null mode = %+v, want the default under the kept parent", g)
	}
	put(map[string]any{"name": "child", "selector": "role=db", "parent_id": nil})
	if g := f.treeGroups(t, f.groupsURL())["child"]; g.ParentID != nil || g.MembershipMode != "" || g.Depth != 1 {
		t.Fatalf("after a null parent = %+v, want top level", g)
	}
}

// TestMonitoringGroupPreviewKeepsTheSavedPlace (fix round 1, M-3): a
// preview that names a saved group but not its parent previews it in its
// saved place, as an update does; an explicit null previews it at the top
// level.
func TestMonitoringGroupPreviewKeepsTheSavedPlace(t *testing.T) {
	f := newChecksFixture(t, "grouppreviewkeep")
	parent := f.createGroup(t, map[string]any{"name": "web", "selector": "role=web"})
	child := f.createGroup(t, map[string]any{"name": "child", "selector": "role=db", "parent_id": parent.ID})
	preview := func(body map[string]any) membersOut {
		t.Helper()
		resp := postJSON(t, f.viewerC, f.groupsURL()+"/preview", body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("preview %v = %d %s", body, resp.StatusCode, mustReadBody(t, resp))
		}
		var out membersOut
		decodeInto(t, resp, &out)
		return out
	}
	// db-1 is not in the parent: a within_parent child does not get it.
	if got := preview(map[string]any{"selector": "role=db", "group_id": child.ID}); got.Count != 0 {
		t.Fatalf("saved place = %+v, want db-1 filtered out", got)
	}
	if got := preview(map[string]any{"selector": "role=db", "group_id": child.ID, "parent_id": nil}); got.Count != 1 {
		t.Fatalf("top level = %+v, want db-1", got)
	}
}
