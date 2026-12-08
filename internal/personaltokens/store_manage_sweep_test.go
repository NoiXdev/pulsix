package personaltokens_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/personaltokens"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestManageSurvivesADatabaseFailureAtEveryStep fails each statement of a
// personal token's life in turn (testdb.QueryFailer.Sweep), on the real
// store: the owner creates a token for two organizations, lists it, moves
// one grant's role and adds a third organization; an admin of one
// organization lists its tokens, blocks the grant there and lifts the
// block; the owner revokes the token. Each run is a fresh set of accounts
// and organizations; every failed statement fails its call with the cause.
func TestManageSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	f := fixture{d: d, q: gen.New(d.Pool()), store: personaltokens.NewSQLStore(d)}
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		s := strconv.Itoa(n)
		u := f.user(t, "sweep-"+s+"@example.test")
		admin := f.user(t, "sweep-admin-"+s+"@example.test")
		a := f.org(t, "sweep-a-"+s, map[uuid.UUID]tenancy.Role{u: tenancy.RoleAdmin, admin: tenancy.RoleOwner})
		b := f.org(t, "sweep-b-"+s, map[uuid.UUID]tenancy.Role{u: tenancy.RoleOperator})
		c := f.org(t, "sweep-c-"+s, map[uuid.UUID]tenancy.Role{u: tenancy.RoleViewer})
		svc := f.sqlService(nil)
		ctx := context.Background()
		return func() error {
			_, created, err := svc.Create(ctx, u, personaltokens.NewToken{Name: "deploy",
				Grants: []personaltokens.GrantInput{{OrgID: a, Role: tenancy.RoleOperator}, {OrgID: b, Role: tenancy.RoleViewer}}})
			if err != nil {
				return err
			}
			if _, err := svc.List(ctx, u); err != nil {
				return err
			}
			grants := []personaltokens.GrantInput{{OrgID: a, Role: tenancy.RoleViewer}, {OrgID: b, Role: tenancy.RoleViewer}, {OrgID: c, Role: tenancy.RoleViewer}}
			if _, _, _, err := svc.Update(ctx, u, created.ID, personaltokens.Change{Grants: &grants}); err != nil {
				return err
			}
			inA := db.WithOrgScope(ctx, a)
			if _, err := svc.ListForOrg(inA, a); err != nil {
				return err
			}
			if _, err := svc.RevokeGrant(inA, a, created.ID, admin); err != nil {
				return err
			}
			if _, err := svc.UnblockGrant(inA, a, created.ID); err != nil {
				return err
			}
			if _, _, err := svc.GrantCount(ctx, created.ID); err != nil {
				return err
			}
			_, err = svc.Revoke(ctx, u, created.ID)
			return err
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 20 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
