package tenancy_test

import (
	"slices"
	"testing"

	"github.com/noixdev/pulsix/internal/tenancy"
)

func TestGrantableExtras(t *testing.T) {
	got := tenancy.GrantableExtras()
	if !slices.Equal(got, []tenancy.Permission{tenancy.PermDevicesApprove}) {
		t.Fatalf("GrantableExtras() = %v, want [devices.approve]", got)
	}
	got[0] = tenancy.PermOrgDelete
	if !tenancy.Grantable(tenancy.PermDevicesApprove) || tenancy.Grantable(tenancy.PermOrgDelete) {
		t.Fatal("GrantableExtras must return a copy")
	}
	for _, p := range []tenancy.Permission{tenancy.PermHostsWrite, tenancy.PermMembersManage, "", "bogus"} {
		if tenancy.Grantable(p) {
			t.Errorf("Grantable(%q) = true, want false", p)
		}
	}
}

// TestGrantableExtrasAreInTheMatrix: a grantable extra must have a minimum
// role, or a granter's own role could never be checked against it.
func TestGrantableExtrasAreInTheMatrix(t *testing.T) {
	for _, p := range tenancy.GrantableExtras() {
		if !tenancy.Allows(tenancy.RoleOwner, p) {
			t.Errorf("%s is grantable but not in the role matrix", p)
		}
	}
}

func TestAllowsWithExtras(t *testing.T) {
	approve := []tenancy.Permission{tenancy.PermDevicesApprove}
	cases := []struct {
		name   string
		role   tenancy.Role
		extras []tenancy.Permission
		perm   tenancy.Permission
		want   bool
	}{
		{"role alone", tenancy.RoleOperator, nil, tenancy.PermDevicesApprove, true},
		{"viewer without extra", tenancy.RoleViewer, nil, tenancy.PermDevicesApprove, false},
		{"viewer with extra", tenancy.RoleViewer, approve, tenancy.PermDevicesApprove, true},
		{"extra opens only its own permission", tenancy.RoleViewer, approve, tenancy.PermHostsWrite, false},
		{"extra does not open agents.write", tenancy.RoleViewer, approve, tenancy.PermAgentsWrite, false},
		{"role still answers the rest", tenancy.RoleViewer, approve, tenancy.PermHostsRead, true},
		{"a non-grantable stored extra grants nothing", tenancy.RoleViewer, []tenancy.Permission{tenancy.PermMembersManage}, tenancy.PermMembersManage, false},
		{"unknown role with extra", tenancy.Role("bogus"), approve, tenancy.PermDevicesApprove, true},
		{"empty role without extra", "", nil, tenancy.PermDevicesApprove, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := tenancy.AllowsWithExtras(c.role, c.extras, c.perm); got != c.want {
				t.Fatalf("AllowsWithExtras(%q, %v, %q) = %v, want %v", c.role, c.extras, c.perm, got, c.want)
			}
		})
	}
}

// TestNoAreaGrantsAGrantableExtra pins owner decision 5 of the rollout
// spec: an assistant token never reaches an extra, not even through an area.
func TestNoAreaGrantsAGrantableExtra(t *testing.T) {
	for _, p := range tenancy.GrantableExtras() {
		if tenancy.AreasAllow(tenancy.Areas(), p) {
			t.Errorf("an area grants %s", p)
		}
	}
}
