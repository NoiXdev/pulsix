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

// TestOnlyAPersonalOnlyAreaGrantsAnExtra: owner decision 5 of the rollout
// spec as widened by backlog 2.152: only an area an organization token can
// never hold grants a grantable permission, so an assistant reaches an
// extra only as a personal token acting for its member.
func TestOnlyAPersonalOnlyAreaGrantsAnExtra(t *testing.T) {
	for _, p := range tenancy.GrantableExtras() {
		for _, a := range tenancy.Areas() {
			if tenancy.AreasAllow([]tenancy.Area{a}, p) && !tenancy.PersonalOnlyArea(a) {
				t.Errorf("area %s grants %s and an organization token may hold it", a, p)
			}
		}
	}
}
