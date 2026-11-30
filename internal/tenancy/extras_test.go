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

// TestNoAreaGrantsAGrantableExtra pins owner decision 5 of the rollout
// spec: an assistant token never reaches an extra, not even through an area.
func TestNoAreaGrantsAGrantableExtra(t *testing.T) {
	for _, p := range tenancy.GrantableExtras() {
		if tenancy.AreasAllow(tenancy.Areas(), p) {
			t.Errorf("an area grants %s", p)
		}
	}
}
