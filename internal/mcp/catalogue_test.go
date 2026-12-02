package mcp

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/tenancy"
)

func catalogueByName(t *testing.T, role tenancy.Role, extras []tenancy.Permission) ([]CatalogueTool, map[string]CatalogueTool) {
	t.Helper()
	tools, err := Catalogue(context.Background(), role, extras)
	if err != nil {
		t.Fatalf("Catalogue: %v", err)
	}
	by := map[string]CatalogueTool{}
	for _, tl := range tools {
		by[tl.Name] = tl
	}
	return tools, by
}

// TestCatalogueListsEveryRegistryTool (backlog 2.153): the catalogue is
// generated from the registry, so every tool an assistant can be offered
// is in it, once, in the registry's order.
func TestCatalogueListsEveryRegistryTool(t *testing.T) {
	tools, _ := catalogueByName(t, tenancy.RoleOwner, nil)
	var want, got []string
	for _, tl := range registry() {
		want = append(want, tl.name)
	}
	for _, tl := range tools {
		got = append(got, tl.Name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("catalogue tools =\n%v\nregistry =\n%v", got, want)
	}
	for _, tl := range tools {
		if tl.Title == "" || tl.Description == "" {
			t.Errorf("%s: title %q, description %q", tl.Name, tl.Title, tl.Description)
		}
	}
}

// TestCatalogueFacts: the hints are the tool's annotations and the area
// facts are tenancy's, as allowedFor decides them.
func TestCatalogueFacts(t *testing.T) {
	_, by := catalogueByName(t, tenancy.RoleOwner, nil)
	cases := []struct {
		name                  string
		readOnly, destructive bool
		area                  tenancy.Area
		minRole               tenancy.Role
		personalOnly          bool
		extras                []tenancy.Permission
	}{
		{"list_hosts", true, false, tenancy.AreaInventoryRead, tenancy.RoleViewer, false, nil},
		{"add_monitoring_group_host", false, false, tenancy.AreaMonitoringWrite, tenancy.RoleOperator, false, nil},
		{"reject_device", false, true, tenancy.AreaDevicesApprove, tenancy.RoleOperator, true, []tenancy.Permission{tenancy.PermDevicesApprove}},
		{"list_waiting_devices", true, false, tenancy.AreaDevicesApprove, tenancy.RoleOperator, true, []tenancy.Permission{tenancy.PermDevicesApprove}},
		{"delete_schedule", false, true, tenancy.AreaAutomationRequest, tenancy.RoleOperator, false, nil},
	}
	for _, tc := range cases {
		tl, ok := by[tc.name]
		if !ok {
			t.Fatalf("no tool %s", tc.name)
		}
		if tl.ReadOnly != tc.readOnly || tl.Destructive != tc.destructive {
			t.Errorf("%s: read-only %v destructive %v, want %v %v", tc.name, tl.ReadOnly, tl.Destructive, tc.readOnly, tc.destructive)
		}
		if tl.Area != tc.area || tl.MinimumRole != tc.minRole || tl.PersonalOnly != tc.personalOnly {
			t.Errorf("%s: area %s min %s personal %v, want %s %s %v", tc.name, tl.Area, tl.MinimumRole, tl.PersonalOnly, tc.area, tc.minRole, tc.personalOnly)
		}
		if !slices.Equal(tl.ExtraPermissions, tc.extras) {
			t.Errorf("%s: extra permissions %v, want %v", tc.name, tl.ExtraPermissions, tc.extras)
		}
		perms, _ := tenancy.AreaPermissions(tc.area)
		if !slices.Equal(tl.Permissions, perms) {
			t.Errorf("%s: permissions %v, want %v", tc.name, tl.Permissions, perms)
		}
	}
}

// TestCatalogueInputs: the inputs are the tool's input schema in field
// order, for define and defineExact tools alike.
func TestCatalogueInputs(t *testing.T) {
	_, by := catalogueByName(t, tenancy.RoleOwner, nil)
	add := by["add_monitoring_group_host"].Inputs
	want := []CatalogueInput{
		{Name: "monitoring_group_id", Type: "string", Required: true, Description: "the monitoring group's id (list_monitoring_groups)"},
		{Name: "host_id", Type: "string", Required: true, Description: "the host's id (list_hosts or list_agents)"},
	}
	if !slices.Equal(add, want) {
		t.Fatalf("add_monitoring_group_host inputs = %+v", add)
	}

	run := by["request_run"].Inputs
	var names []string
	types := map[string]string{}
	required := map[string]bool{}
	for _, in := range run {
		names = append(names, in.Name)
		types[in.Name] = in.Type
		required[in.Name] = in.Required
	}
	wantNames := []string{"template_id", "host_id", "reason", "check_mode", "diff", "extra_vars", "host_ids", "limit", "expires_in", "sync_first"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("request_run inputs = %v", names)
	}
	for name, typ := range map[string]string{"template_id": "string", "check_mode": "boolean", "diff": "boolean", "extra_vars": "object", "host_ids": "array of string", "expires_in": "integer"} {
		if types[name] != typ {
			t.Errorf("request_run %s type = %q, want %q", name, types[name], typ)
		}
	}
	if !required["template_id"] || !required["reason"] || required["host_id"] || required["sync_first"] {
		t.Errorf("request_run required = %v", required)
	}
}

// TestCatalogueAvailability: a tool is available when the member's role,
// with the extras they hold, covers its area; it is listed either way.
func TestCatalogueAvailability(t *testing.T) {
	cases := []struct {
		role   tenancy.Role
		extras []tenancy.Permission
		tool   string
		want   bool
	}{
		{tenancy.RoleViewer, nil, "list_hosts", true},
		{tenancy.RoleViewer, nil, "add_monitoring_group_host", false},
		{tenancy.RoleViewer, nil, "approve_device", false},
		{tenancy.RoleViewer, []tenancy.Permission{tenancy.PermDevicesApprove}, "approve_device", true},
		{tenancy.RoleOperator, nil, "approve_device", true},
		{"", nil, "list_hosts", false},
	}
	for _, tc := range cases {
		tools, by := catalogueByName(t, tc.role, tc.extras)
		if len(tools) != len(registry()) {
			t.Fatalf("as %q: %d tools listed, want all %d", tc.role, len(tools), len(registry()))
		}
		if got := by[tc.tool].Available; got != tc.want {
			t.Errorf("%s as %q with %v: available %v, want %v", tc.tool, tc.role, tc.extras, got, tc.want)
		}
	}
}

// TestCatalogueAgreesWithAllowedFor (backlog 2.153 fix round 1): a tool is
// shown available exactly when the endpoint would offer it to a personal
// token holding every area, and available and not personal-only exactly
// when it would offer it to an organization token holding every area an
// organization token may hold. A new gating condition in allowedFor that
// the catalogue does not know fails here.
func TestCatalogueAgreesWithAllowedFor(t *testing.T) {
	all := tenancy.Areas()
	var orgAreas []tenancy.Area
	for _, a := range all {
		if !tenancy.PersonalOnlyArea(a) {
			orgAreas = append(orgAreas, a)
		}
	}
	approve := []tenancy.Permission{tenancy.PermDevicesApprove}
	cases := []struct {
		role   tenancy.Role
		extras []tenancy.Permission
	}{
		{tenancy.RoleViewer, nil},
		{tenancy.RoleViewer, approve},
		{tenancy.RoleOperator, nil},
		{tenancy.RoleAdmin, nil},
		{tenancy.RoleOwner, approve},
		{"", nil},
	}
	for _, tc := range cases {
		_, by := catalogueByName(t, tc.role, tc.extras)
		for _, d := range registry() {
			entry := by[d.name]
			if want := d.allowedFor(all, tc.role, tc.extras, true); entry.Available != want {
				t.Errorf("%s as %q with %v: available %v, a personal token is offered it: %v", d.name, tc.role, tc.extras, entry.Available, want)
			}
			if want := d.allowedFor(orgAreas, tc.role, tc.extras, false); (entry.Available && !entry.PersonalOnly) != want {
				t.Errorf("%s as %q with %v: available %v personal-only %v, an organization token is offered it: %v", d.name, tc.role, tc.extras, entry.Available, entry.PersonalOnly, want)
			}
		}
	}
}

// TestMonitoringGroupToolsDescribeNesting (backlog 4.1a, plan R22): the
// read tools tell an assistant that groups nest, what a child's members
// mean for its ancestors, and where an effective rule comes from.
func TestMonitoringGroupToolsDescribeNesting(t *testing.T) {
	_, by := catalogueByName(t, tenancy.RoleOwner, nil)
	for name, words := range map[string][]string{
		"list_monitoring_groups":        {"parent", "path", "within_parent", "independent"},
		"get_monitoring_group":          {"parent", "path"},
		"list_monitoring_group_members": {"child", "via", "filtered"},
		"get_host_effective_rules":      {"overrides", "conflict", "switched_off"},
		// Fix round 1, M-7: the entry tools under nesting.
		"add_monitoring_group_host":     {"filtered", "parent group"},
		"exclude_monitoring_group_host": {"child groups"},
		"remove_monitoring_group_entry": {"filtered"},
	} {
		for _, w := range words {
			if !strings.Contains(by[name].Description, w) {
				t.Errorf("%s: description does not mention %q: %s", name, w, by[name].Description)
			}
		}
	}
}
