package tenancy_test

import (
	"testing"

	"github.com/noixdev/pulsix/internal/tenancy"
)

func TestRoleMatrix(t *testing.T) {
	cases := []struct {
		role tenancy.Role
		perm tenancy.Permission
		want bool
	}{
		{tenancy.RoleOwner, tenancy.PermOrgManage, true},
		{tenancy.RoleOwner, tenancy.PermOrgDelete, true},
		{tenancy.RoleAdmin, tenancy.PermOrgManage, true},
		{tenancy.RoleAdmin, tenancy.PermOrgDelete, false},
		{tenancy.RoleAdmin, tenancy.PermMembersManage, true},
		{tenancy.RoleAdmin, tenancy.PermTokensManage, true},
		{tenancy.RoleOperator, tenancy.PermMembersManage, false},
		{tenancy.RoleOperator, tenancy.PermTokensManage, false},
		{tenancy.RoleOperator, tenancy.PermHostsWrite, true},
		{tenancy.RoleOperator, tenancy.PermHostsRead, true},
		{tenancy.RoleOperator, tenancy.PermAuditRead, true},
		{tenancy.RoleViewer, tenancy.PermHostsWrite, false},
		{tenancy.RoleViewer, tenancy.PermHostsRead, true},
		{tenancy.RoleViewer, tenancy.PermAuditRead, false},
		{tenancy.Role("bogus"), tenancy.PermHostsRead, false},
		{tenancy.RoleOwner, tenancy.Permission("bogus.perm"), false},
		{tenancy.RoleViewer, tenancy.PermInventoryRead, true},
		{tenancy.RoleViewer, tenancy.PermInventoryWrite, false},
		{tenancy.RoleOperator, tenancy.PermInventoryWrite, true},
		{tenancy.RoleViewer, tenancy.PermCredentialsRead, false},
		{tenancy.RoleOperator, tenancy.PermCredentialsRead, true},
		{tenancy.RoleOperator, tenancy.PermCredentialsWrite, false},
		{tenancy.RoleAdmin, tenancy.PermCredentialsWrite, true},
		{tenancy.RoleViewer, tenancy.PermReposRead, true},
		{tenancy.RoleViewer, tenancy.PermReposWrite, false},
		{tenancy.RoleOperator, tenancy.PermReposWrite, true},
		{tenancy.RoleViewer, tenancy.PermPlaybooksRead, true},
		{tenancy.RoleViewer, tenancy.PermPlaybooksWrite, false},
		{tenancy.RoleOperator, tenancy.PermPlaybooksWrite, true},
		{tenancy.RoleViewer, tenancy.PermJobsRead, true},
		{tenancy.RoleViewer, tenancy.PermJobsRun, false},
		{tenancy.RoleOperator, tenancy.PermJobsRun, true},
		{tenancy.RoleOperator, tenancy.PermWorkersRead, false},
		{tenancy.RoleOperator, tenancy.PermWorkersWrite, false},
		{tenancy.RoleAdmin, tenancy.PermWorkersRead, true},
		{tenancy.RoleAdmin, tenancy.PermWorkersWrite, true},
		{tenancy.RoleOwner, tenancy.PermWorkersWrite, true},
		{tenancy.RoleViewer, tenancy.PermChannelsRead, false},
		{tenancy.RoleOperator, tenancy.PermChannelsRead, true},
		{tenancy.RoleOperator, tenancy.PermChannelsWrite, false},
		{tenancy.RoleAdmin, tenancy.PermChannelsWrite, true},
		// Agents are part of operating a host, not of running the
		// platform: a viewer sees which hosts report, an operator
		// enrolls and revokes them.
		// Approving devices (backlog 3.137) sits at hosts.write's bar:
		// whoever may change hosts by role may approve one.
		{tenancy.RoleViewer, tenancy.PermDevicesApprove, false},
		{tenancy.RoleOperator, tenancy.PermDevicesApprove, true},
		{tenancy.RoleViewer, tenancy.PermAgentsRead, true},
		{tenancy.RoleViewer, tenancy.PermAgentsWrite, false},
		{tenancy.RoleOperator, tenancy.PermAgentsWrite, true},
		{tenancy.RoleAdmin, tenancy.PermAgentsWrite, true},
		{tenancy.RoleViewer, tenancy.PermMaintenanceRead, true},
		{tenancy.RoleViewer, tenancy.PermMaintenanceWrite, false},
		{tenancy.RoleOperator, tenancy.PermMaintenanceWrite, true},
		// Status pages (spec 2026-12-01): every member reads them, operators
		// edit them, the same bar as checks.write.
		{tenancy.RoleViewer, tenancy.PermStatusPagesRead, true},
		{tenancy.RoleViewer, tenancy.PermStatusPagesWrite, false},
		{tenancy.RoleOperator, tenancy.PermStatusPagesWrite, true},
		{tenancy.RoleAdmin, tenancy.PermStatusPagesWrite, true},
		// Monitoring checks (v0.3b-1) mirror agents exactly: what is
		// measured on a host is part of operating it, so a viewer reads
		// the definitions, groups, effective sets and graphs, and an
		// operator edits them.
		{tenancy.RoleViewer, tenancy.PermChecksRead, true},
		{tenancy.RoleViewer, tenancy.PermChecksWrite, false},
		{tenancy.RoleOperator, tenancy.PermChecksRead, true},
		{tenancy.RoleOperator, tenancy.PermChecksWrite, true},
		{tenancy.RoleAdmin, tenancy.PermChecksWrite, true},
		{tenancy.RoleOwner, tenancy.PermChecksWrite, true},
		// Handling an alert (acknowledge, snooze) is narrower than
		// checks.write: an assistant may do it without editing checks.
		{tenancy.RoleViewer, tenancy.PermAlertsHandle, false},
		{tenancy.RoleOperator, tenancy.PermAlertsHandle, true},
		{tenancy.RoleAdmin, tenancy.PermAlertsHandle, true},
	}
	for _, c := range cases {
		if got := tenancy.Allows(c.role, c.perm); got != c.want {
			t.Errorf("Allows(%s, %s) = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
}

func TestRoleOrdering(t *testing.T) {
	if tenancy.Lower(tenancy.RoleOwner, tenancy.RoleOperator) != tenancy.RoleOperator {
		t.Fatal("Lower(owner, operator) != operator")
	}
	if tenancy.Lower(tenancy.RoleViewer, tenancy.RoleAdmin) != tenancy.RoleViewer {
		t.Fatal("Lower(viewer, admin) != viewer")
	}
	if tenancy.Lower(tenancy.RoleAdmin, tenancy.RoleAdmin) != tenancy.RoleAdmin {
		t.Fatal("Lower(admin, admin) != admin")
	}
}

func TestValid(t *testing.T) {
	for _, r := range []tenancy.Role{tenancy.RoleOwner, tenancy.RoleAdmin, tenancy.RoleOperator, tenancy.RoleViewer} {
		if !tenancy.Valid(r) {
			t.Errorf("Valid(%s) = false, want true", r)
		}
	}
	if tenancy.Valid(tenancy.Role("bogus")) {
		t.Error("Valid(bogus) = true, want false")
	}
}

// TestHighest: the most privileged of several roles, for validating a
// personal token's areas against its highest grant cap (backlog 3.100).
// An unknown role ranks lowest, as in Lower, so it never wins over a
// known one; no roles at all is the empty role.
func TestHighest(t *testing.T) {
	cases := []struct {
		name  string
		roles []tenancy.Role
		want  tenancy.Role
	}{
		{"none", nil, ""},
		{"one", []tenancy.Role{tenancy.RoleViewer}, tenancy.RoleViewer},
		{"owner wins", []tenancy.Role{tenancy.RoleViewer, tenancy.RoleOwner, tenancy.RoleAdmin}, tenancy.RoleOwner},
		{"operator over viewer", []tenancy.Role{tenancy.RoleOperator, tenancy.RoleViewer}, tenancy.RoleOperator},
		{"unknown loses", []tenancy.Role{tenancy.Role("root"), tenancy.RoleViewer}, tenancy.RoleViewer},
		{"unknown loses in any order", []tenancy.Role{tenancy.RoleViewer, tenancy.Role("root")}, tenancy.RoleViewer},
		{"only unknown", []tenancy.Role{tenancy.Role("root")}, tenancy.Role("root")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tenancy.Highest(tc.roles...); got != tc.want {
				t.Fatalf("Highest(%v) = %q, want %q", tc.roles, got, tc.want)
			}
		})
	}
}
