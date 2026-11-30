package tenancy_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// The fake store's extra permissions mirror the table: an update of a
// non-member is ErrNotFound, decide's error writes nothing, and the result
// is the difference the write made plus the stored set.
func (f *fakeStore) UpdateExtraPermissions(_ context.Context, orgID, userID uuid.UUID, decide func(tenancy.Role, []tenancy.Permission) ([]tenancy.Permission, error)) (tenancy.ExtraChange, error) {
	if err := f.take("UpdateExtraPermissions"); err != nil {
		return tenancy.ExtraChange{}, err
	}
	key := [2]uuid.UUID{orgID, userID}
	role, ok := f.memberships[key]
	if !ok {
		return tenancy.ExtraChange{}, tenancy.ErrNotFound
	}
	before := slices.Clone(f.extras[key])
	want, err := decide(role, slices.Clone(before))
	if err != nil {
		return tenancy.ExtraChange{}, err
	}
	var ch tenancy.ExtraChange
	for _, p := range before {
		if !slices.Contains(want, p) {
			ch.Revoked = append(ch.Revoked, p)
		}
	}
	for _, p := range want {
		if !slices.Contains(before, p) {
			ch.Granted = append(ch.Granted, p)
		}
	}
	if f.extras == nil {
		f.extras = map[[2]uuid.UUID][]tenancy.Permission{}
	}
	f.extras[key] = slices.Clone(want)
	ch.Now = slices.Clone(want)
	return ch, nil
}

func (f *fakeStore) HasExtraPermission(_ context.Context, orgID, userID uuid.UUID, perm tenancy.Permission) (bool, error) {
	if err := f.take("HasExtraPermission"); err != nil {
		return false, err
	}
	return slices.Contains(f.extras[[2]uuid.UUID{orgID, userID}], perm), nil
}

func extrasService(t *testing.T) (*tenancy.Service, *fakeStore, uuid.UUID, uuid.UUID) {
	t.Helper()
	st := newFakeStore()
	org := uuid.Must(uuid.NewV7())
	target := st.addUser("viewer@example.test", true)
	st.addMember(org, target, tenancy.RoleViewer)
	return tenancy.NewService(st, &fakeMailer{}, testPublicURL, time.Now), st, org, target
}

func TestSetExtraPermissions(t *testing.T) {
	svc, _, org, target := extrasService(t)
	ctx := context.Background()
	approve := []tenancy.Permission{tenancy.PermDevicesApprove}

	ch, err := svc.SetExtraPermissions(ctx, org, tenancy.RoleAdmin, target, []tenancy.Permission{tenancy.PermDevicesApprove, tenancy.PermDevicesApprove})
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if !slices.Equal(ch.Granted, approve) || len(ch.Revoked) != 0 || !slices.Equal(ch.Now, approve) {
		t.Fatalf("grant change = %+v", ch)
	}
	if has, err := svc.HasExtraPermission(ctx, org, target, tenancy.PermDevicesApprove); err != nil || !has {
		t.Fatalf("HasExtraPermission = %v, %v", has, err)
	}
	ch, err = svc.SetExtraPermissions(ctx, org, tenancy.RoleAdmin, target, nil)
	if err != nil || len(ch.Granted) != 0 || !slices.Equal(ch.Revoked, approve) || len(ch.Now) != 0 || ch.Now == nil {
		t.Fatalf("revoke change = %+v, %v", ch, err)
	}
}

func TestSetExtraPermissionsRefuses(t *testing.T) {
	cases := []struct {
		name   string
		role   tenancy.Role
		target func(org, member uuid.UUID) uuid.UUID
		perms  []tenancy.Permission
		want   error
	}{
		{"a permission that is not grantable", tenancy.RoleOwner, nil, []tenancy.Permission{tenancy.PermHostsWrite}, tenancy.ErrInvalidInput},
		{"an unknown permission", tenancy.RoleOwner, nil, []tenancy.Permission{"bogus"}, tenancy.ErrInvalidInput},
		{"not a member", tenancy.RoleOwner, func(_, _ uuid.UUID) uuid.UUID { return uuid.Must(uuid.NewV7()) }, []tenancy.Permission{tenancy.PermDevicesApprove}, tenancy.ErrNotFound},
		{"not a member, empty set", tenancy.RoleOwner, func(_, _ uuid.UUID) uuid.UUID { return uuid.Must(uuid.NewV7()) }, nil, tenancy.ErrNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, _, org, member := extrasService(t)
			target := member
			if c.target != nil {
				target = c.target(org, member)
			}
			if _, err := svc.SetExtraPermissions(context.Background(), org, c.role, target, c.perms); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

// TestSetExtraPermissionsRefusesAboveActorRole: a granter grants only what
// their own effective role holds (ruling R7). A viewer-capped caller stands
// in for a future extra above the members.manage bar; revoking stays open.
func TestSetExtraPermissionsRefusesAboveActorRole(t *testing.T) {
	svc, st, org, target := extrasService(t)
	ctx := context.Background()
	if _, err := svc.SetExtraPermissions(ctx, org, tenancy.RoleViewer, target, []tenancy.Permission{tenancy.PermDevicesApprove}); !errors.Is(err, tenancy.ErrForbidden) {
		t.Fatalf("grant above the actor's role: %v, want ErrForbidden", err)
	}
	st.extras = map[[2]uuid.UUID][]tenancy.Permission{{org, target}: {tenancy.PermDevicesApprove}}
	if _, err := svc.SetExtraPermissions(ctx, org, tenancy.RoleViewer, target, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatalf("keeping an extra already held: %v", err)
	}
	if _, err := svc.SetExtraPermissions(ctx, org, tenancy.RoleViewer, target, nil); err != nil {
		t.Fatalf("revoking: %v", err)
	}
}

// TestHasExtraPermissionOnlyAsksForGrantable: a permission off the
// allow-list is never an extra, even if a row names it, and the store is
// not asked.
func TestHasExtraPermissionOnlyAsksForGrantable(t *testing.T) {
	svc, st, org, target := extrasService(t)
	st.extras = map[[2]uuid.UUID][]tenancy.Permission{{org, target}: {tenancy.PermHostsWrite}}
	st.failNext["HasExtraPermission"] = errors.New("must not be asked")
	if has, err := svc.HasExtraPermission(context.Background(), org, target, tenancy.PermHostsWrite); err != nil || has {
		t.Fatalf("HasExtraPermission(hosts.write) = %v, %v; want false, nil", has, err)
	}
}

// TestListMembersShowsOnlyGrantableExtras: a stored name the release does
// not list is left out.
func TestListMembersShowsOnlyGrantableExtras(t *testing.T) {
	svc, st, org, target := extrasService(t)
	st.extras = map[[2]uuid.UUID][]tenancy.Permission{{org, target}: {tenancy.PermDevicesApprove, "retired.perm"}}
	members, err := svc.ListMembers(context.Background(), org)
	if err != nil || len(members) != 1 {
		t.Fatalf("ListMembers = %v, %v", members, err)
	}
	if !slices.Equal(members[0].ExtraPermissions, []tenancy.Permission{tenancy.PermDevicesApprove}) {
		t.Fatalf("extras = %v", members[0].ExtraPermissions)
	}
}

func TestRemoveMemberDropsExtras(t *testing.T) {
	svc, st, org, target := extrasService(t)
	owner := st.addUser("owner@example.test", true)
	st.addMember(org, owner, tenancy.RoleOwner)
	ctx := context.Background()
	if _, err := svc.SetExtraPermissions(ctx, org, tenancy.RoleOwner, target, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveMember(ctx, org, tenancy.RoleOwner, owner, target); err != nil {
		t.Fatal(err)
	}
	st.addMember(org, target, tenancy.RoleViewer)
	if has, _ := svc.HasExtraPermission(ctx, org, target, tenancy.PermDevicesApprove); has {
		t.Fatal("extra survived removal and rejoining")
	}
}

// TestSetExtraPermissionsRefusesExtraInRole: an extra is stored only while
// the member's role does not already hold it (ruling R13).
func TestSetExtraPermissionsRefusesExtraInRole(t *testing.T) {
	for _, role := range []tenancy.Role{tenancy.RoleOperator, tenancy.RoleAdmin, tenancy.RoleOwner} {
		t.Run(string(role), func(t *testing.T) {
			svc, st, org, target := extrasService(t)
			st.memberships[[2]uuid.UUID{org, target}] = role
			_, err := svc.SetExtraPermissions(context.Background(), org, tenancy.RoleOwner, target, []tenancy.Permission{tenancy.PermDevicesApprove})
			if !errors.Is(err, tenancy.ErrExtraInRole) || !strings.Contains(err.Error(), "devices.approve") {
				t.Fatalf("err = %v, want ErrExtraInRole naming devices.approve", err)
			}
			if len(st.extras[[2]uuid.UUID{org, target}]) != 0 {
				t.Fatal("a refused extra was stored")
			}
		})
	}
}

// TestChangeRoleDropsExtrasTheNewRoleHolds: a promotion to a role that
// holds an extra drops it, so a later demotion cannot bring it back to
// life; a role change keeps the extras the new role lacks (ruling R13).
func TestChangeRoleDropsExtrasTheNewRoleHolds(t *testing.T) {
	svc, st, org, target := extrasService(t)
	owner := st.addUser("owner-r13@example.test", true)
	st.addMember(org, owner, tenancy.RoleOwner)
	ctx := context.Background()
	if _, err := svc.SetExtraPermissions(ctx, org, tenancy.RoleOwner, target, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	dropped, err := svc.ChangeRole(ctx, org, tenancy.RoleOwner, owner, target, tenancy.RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dropped, []tenancy.Permission{tenancy.PermDevicesApprove}) {
		t.Fatalf("ChangeRole reported dropped %v, want [devices.approve]", dropped)
	}
	if has, _ := svc.HasExtraPermission(ctx, org, target, tenancy.PermDevicesApprove); has {
		t.Fatal("the promotion kept an extra the new role holds")
	}
	if _, err := svc.ChangeRole(ctx, org, tenancy.RoleOwner, owner, target, tenancy.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if has, _ := svc.HasExtraPermission(ctx, org, target, tenancy.PermDevicesApprove); has {
		t.Fatal("the demotion brought a dropped extra back")
	}
}

// TestChangeRoleKeepsExtrasOnDemotion: a demotion drops nothing. The member
// starts as an admin holding a planted extra, which stands in for one above
// the old role's bar (R13 makes that the only kind a member can hold); the
// demotion to viewer, a role that lacks it, keeps it.
func TestChangeRoleKeepsExtrasOnDemotion(t *testing.T) {
	svc, st, org, target := extrasService(t)
	owner := st.addUser("owner-demote@example.test", true)
	st.addMember(org, owner, tenancy.RoleOwner)
	st.memberships[[2]uuid.UUID{org, target}] = tenancy.RoleAdmin
	st.extras = map[[2]uuid.UUID][]tenancy.Permission{{org, target}: {tenancy.PermDevicesApprove}}
	ctx := context.Background()
	dropped, err := svc.ChangeRole(ctx, org, tenancy.RoleOwner, owner, target, tenancy.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 0 {
		t.Fatalf("a demotion reported dropped extras %v", dropped)
	}
	if has, _ := svc.HasExtraPermission(ctx, org, target, tenancy.PermDevicesApprove); !has {
		t.Fatal("the demotion from admin to viewer dropped an extra the new role lacks")
	}
}
