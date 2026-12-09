package setup_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/setup"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestSQLStoreWrapsDatabaseFailures fails each statement of the store in
// turn (testdb.QueryFailer): the failure comes back wrapped with what the
// store did, the driver's error still reachable; an unset setting stays
// ErrNotFound.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	st := setup.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	id := uuid.New()
	if _, err := st.LoadSetting(ctx, "no-such-setting"); !errors.Is(err, setup.ErrNotFound) {
		t.Fatalf("LoadSetting of an unset key = %v, want ErrNotFound", err)
	}
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"AdminExists", "InstanceAdminExists", "check instance administrator: ", func() error { _, err := st.AdminExists(ctx); return err }},
		{"AdminMFAEnrolled", "InstanceAdminMFAEnrolled", "check administrator second factor: ", func() error { _, err := st.AdminMFAEnrolled(ctx); return err }},
		{"CreateAdmin", "CreateInstanceAdmin", "create instance administrator: ", func() error {
			return st.CreateAdmin(ctx, setup.AdminUser{ID: id, Email: "a@fail.test", DisplayName: "A", PasswordHash: "h"})
		}},
		{"CreateOrg", "CreateOrganization", "create organization: ", func() error { return st.CreateOrg(ctx, tenancy.Org{ID: id, Slug: "s", Name: "S"}) }},
		{"AddMembership", "AddMembership", "add membership: ", func() error { return st.AddMembership(ctx, id, id, tenancy.RoleOwner) }},
		{"SaveSetting", "UpsertInstanceSetting", "save instance setting: ", func() error { return st.SaveSetting(ctx, "k", []byte("v")) }},
		{"LoadSetting", "GetInstanceSetting", "get instance setting: ", func() error { _, err := st.LoadSetting(ctx, "k"); return err }},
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
}
