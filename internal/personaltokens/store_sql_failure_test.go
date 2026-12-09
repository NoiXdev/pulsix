package personaltokens_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/personaltokens"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestSQLStoreSurfacesDatabaseFailures fails each statement of the store in
// turn (testdb.QueryFailer): the store hands the failure back wrapped with
// what it did, and the driver's error stays reachable for errors.Is.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	st := personaltokens.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	user, org, id := uuid.New(), uuid.New(), uuid.New()

	tests := []struct {
		name  string
		query string // the sqlc query that fails
		want  string // the store's wrap prefix
		call  func() error
	}{
		{"InsertToken", "InsertPersonalToken", "insert personal token: ", func() error {
			_, err := st.InsertToken(ctx, auth.PersonalToken{ID: id, UserID: user, Name: "t"}, []byte("h"))
			return err
		}},
		{"InsertGrant", "InsertPersonalTokenGrant", "insert personal token grant: ", func() error { return st.InsertGrant(ctx, id, user, org, tenancy.RoleViewer) }},
		{"Cap", "GetPersonalTokenGrant", "get personal token grant: ", func() error { _, _, err := st.Cap(ctx, id, org); return err }},
		{"Allowed", "PersonalTokensAllowed", "read personal tokens allowed: ", func() error { _, err := st.Allowed(ctx, org); return err }},
		{"SetAllowed", "SetPersonalTokensAllowed", "set personal token switch: ", func() error { return st.SetAllowed(ctx, org, true) }},
		{"TouchGrant", "TouchPersonalTokenGrant", "touch personal token grant: ", func() error { return st.TouchGrant(ctx, id, org) }},
		{"BlockGrant", "BlockPersonalTokenGrantEntry", "block personal token grant: ", func() error { _, err := st.BlockGrant(ctx, id, org, user); return err }},
		{"CountTokens", "CountPersonalTokens", "count personal tokens: ", func() error { _, err := st.CountTokens(ctx, user); return err }},
		{"Token", "GetPersonalToken", "get personal token: ", func() error { _, err := st.Token(ctx, user, id); return err }},
		{"Tokens", "ListPersonalTokens", "list personal tokens: ", func() error { _, err := st.Tokens(ctx, user); return err }},
		{"UserGrants", "ListPersonalTokenGrantsForUser", "list personal token grants of user: ", func() error { _, err := st.UserGrants(ctx, user); return err }},
		{"TokenGrants", "ListPersonalTokenGrantsForToken", "list personal token grants of token: ", func() error { _, err := st.TokenGrants(ctx, id); return err }},
		{"UpdateToken", "UpdatePersonalToken", "update personal token: ", func() error {
			_, err := st.UpdateToken(ctx, auth.PersonalToken{ID: id, UserID: user, Name: "t"})
			return err
		}},
		{"SetGrantRole", "SetPersonalTokenGrantRole", "set personal token grant role: ", func() error { return st.SetGrantRole(ctx, id, org, tenancy.RoleViewer) }},
		{"DeleteGrant", "DeletePersonalTokenGrant", "delete personal token grant: ", func() error { return st.DeleteGrant(ctx, id, org) }},
		{"RevokeToken", "RevokePersonalToken", "revoke personal token: ", func() error { return st.RevokeToken(ctx, user, id) }},
		{"LiveGrants", "CountLivePersonalTokenGrants", "count live personal token grants: ", func() error { _, _, err := st.LiveGrants(ctx, id); return err }},
		{"OrgEntries", "ListPersonalTokenGrantsForOrg", "list personal token grants of organization: ", func() error { _, err := st.OrgEntries(ctx, org); return err }},
		{"OrgEntry", "GetPersonalTokenGrantForOrg", "get personal token grant of organization: ", func() error { _, err := st.OrgEntry(ctx, org, id); return err }},
		{"OrgBlocked", "PersonalTokenOrgBlocked", "read personal token owner block: ", func() error { _, err := st.OrgBlocked(ctx, user, org); return err }},
		{"UnblockOwner", "UnblockPersonalTokenOwner", "unblock personal token owner: ", func() error { return st.UnblockOwner(ctx, org, user) }},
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
