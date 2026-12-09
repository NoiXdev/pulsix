package tenancy_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestSQLStoreSurfacesDatabaseFailures fails each statement of the store in
// turn (testdb.QueryFailer): the store hands the failure back wrapped with
// what it did, and the driver's error stays reachable for errors.Is.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := tenancy.NewSQLStore(d)
	ctx := context.Background()
	org, user, id, now := uuid.New(), uuid.New(), uuid.New(), time.Now()
	inv := tenancy.Invite{ID: id, OrgID: org, Email: "x@fail.test", Role: tenancy.RoleViewer, InvitedBy: user, ExpiresAt: now}
	hash := []byte("h")

	tests := []struct {
		name  string
		query string // the sqlc query that fails
		want  string // the store's wrap prefix
		call  func() error
	}{
		{"CreateOrg", "CreateOrganization", "create organization: ", func() error { return st.CreateOrg(ctx, tenancy.Org{ID: id, Slug: "s", Name: "N"}) }},
		{"GetOrgBySlug", "GetOrganizationBySlug", "get organization by slug: ", func() error { _, err := st.GetOrgBySlug(ctx, "s"); return err }},
		{"GetOrgByID", "GetOrganizationByID", "get organization by id: ", func() error { _, err := st.GetOrgByID(ctx, id); return err }},
		{"UpdateOrg", "UpdateOrganization", "update organization: ", func() error { return st.UpdateOrg(ctx, tenancy.Org{ID: id, Name: "N"}) }},
		{"ListOrgsForUser", "ListMembershipsForUser", "list memberships of user: ", func() error { _, err := st.ListOrgsForUser(ctx, user); return err }},
		{"ListAllOrgs", "ListOrganizationOverviews", "list organization overviews: ", func() error { _, err := st.ListAllOrgs(ctx, user); return err }},
		{"GetMembership", "GetMembership", "get membership: ", func() error { _, err := st.GetMembership(ctx, org, user); return err }},
		{"AddMembership", "AddMembership", "add membership: ", func() error { return st.AddMembership(ctx, org, user, tenancy.RoleViewer) }},
		{"UpdateMembershipRole", "UpdateMembershipRole", "update membership role: ", func() error {
			_, err := st.UpdateMembershipRole(ctx, org, user, tenancy.RoleViewer)
			return err
		}},
		{"DeleteMembership", "DeleteMembership", "delete membership: ", func() error { return st.DeleteMembership(ctx, org, user) }},
		{"CountOwners", "CountOwners", "count owners: ", func() error { _, err := st.CountOwners(ctx, org); return err }},
		{"ListMembers", "ListMembers", "list members: ", func() error { _, err := st.ListMembers(ctx, org); return err }},
		{"GetUserByEmail", "GetUserByEmail", "get user by email: ", func() error { _, err := st.GetUserByEmail(ctx, "x@fail.test"); return err }},
		{"CreateUser", "CreateUser", "create user: ", func() error {
			return st.CreateUser(ctx, tenancy.User{ID: id, Email: "x@fail.test", DisplayName: "X"})
		}},
		{"SetUserPasswordAndName", "SetUserPasswordAndName", "set user password and name: ", func() error { return st.SetUserPasswordAndName(ctx, id, "h", "n") }},
		{"DisableUser", "DisableUser", "disable user: ", func() error { _, err := st.DisableUser(ctx, id, now); return err }},
		{"RevokeSessionsForUser", "RevokeSessionsForUser", "revoke sessions of user: ", func() error { return st.RevokeSessionsForUser(ctx, id) }},
		{"RevokeTokensForUser", "RevokeTokensForUser", "revoke organization tokens: ", func() error { return st.RevokeTokensForUser(ctx, id) }},
		{"InsertInvite", "InsertInvite", "insert invite: ", func() error { return st.InsertInvite(ctx, inv, hash) }},
		{"DeleteInvite", "DeleteInvite", "delete invite: ", func() error { return st.DeleteInvite(ctx, org, id) }},
		{"PeekInvite", "PeekInvite", "peek invite: ", func() error { _, err := st.PeekInvite(ctx, hash, now); return err }},
		{"TakeInvite", "TakeInvite", "take invite: ", func() error { _, err := st.TakeInvite(ctx, hash, now); return err }},
		{"ListPendingInvites", "ListPendingInvites", "list pending invites: ", func() error { _, err := st.ListPendingInvites(ctx, org, now); return err }},
		{"RevokeInvite", "RevokeInvite", "revoke invite: ", func() error { return st.RevokeInvite(ctx, org, id) }},
		{"RotateInvite", "RotateInvite", "rotate invite: ", func() error {
			_, _, err := st.RotateInvite(ctx, org, id, tenancy.InviteRotation{TokenHash: hash, ExpiresAt: now, InvitedBy: user})
			return err
		}},
		{"RestoreInvite", "RestoreInvite", "restore invite: ", func() error { return st.RestoreInvite(ctx, org, id, hash, tenancy.InviteRotation{TokenHash: hash}) }},
		{"UpdateExtraPermissions", "LockMembershipRole", "lock membership role: ", func() error {
			_, err := st.UpdateExtraPermissions(ctx, org, user, nil)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failer.Fail(tt.query, 1)
			defer failer.Reset()
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}

	// DisableUser's follow-up lookup of an unknown id.
	t.Run("DisableUser lookup", func(t *testing.T) {
		failer.Fail("GetUserByID", 1)
		defer failer.Reset()
		_, err := st.DisableUser(ctx, uuid.New(), now)
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "get user by id: ") {
			t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, "get user by id: ")
		}
	})
}
