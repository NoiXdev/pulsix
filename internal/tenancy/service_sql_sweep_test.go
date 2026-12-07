package tenancy_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// an organization's membership life in turn (testdb.QueryFailer.Sweep),
// on the real store: it is created, read, renamed and listed; a person is
// invited, the invite listed, resent and accepted; the new member's role
// changes, an extra permission is granted and checked, and the member is
// removed and deactivated. Each run is a fresh owner and organization. A
// failed statement fails its call with the cause.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	svc := tenancy.NewService(tenancy.NewSQLStore(d), &fakeMailer{}, testPublicURL, time.Now)
	ctx := context.Background()
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		k := strconv.Itoa(n)
		owner := seedUser(t, q, "owner-"+k+"@sweep.test")
		return func() error {
			org, err := svc.CreateOrg(ctx, owner, "sweep-"+k, "Sweep "+k)
			if err != nil {
				return err
			}
			if _, err := svc.GetOrgBySlug(ctx, org.Slug); err != nil {
				return err
			}
			if _, err := svc.UpdateOrg(ctx, org.ID, "Renamed "+k); err != nil {
				return err
			}
			if _, err := svc.ListOrgsForUser(ctx, owner); err != nil {
				return err
			}
			if _, err := svc.ListAllOrgs(ctx, true, owner); err != nil {
				return err
			}
			inv, err := svc.Invite(ctx, org.ID, owner, "new-"+k+"@sweep.test", tenancy.RoleOperator)
			if err != nil {
				return err
			}
			if _, err := svc.PendingInvites(ctx, org.ID, true); err != nil {
				return err
			}
			if inv, err = svc.ResendInvite(ctx, org.ID, owner, inv.ID); err != nil {
				return err
			}
			member, _, _, err := svc.AcceptInvite(ctx, owner, inv.Token, "New", "correct horse battery staple")
			if err != nil && !errors.Is(err, tenancy.ErrSignInRequired) {
				return err
			}
			members, err := svc.ListMembers(ctx, org.ID)
			if err != nil {
				return err
			}
			for _, m := range members {
				if m.UserID != owner {
					member = m.UserID
				}
			}
			if _, err := svc.MembershipOf(ctx, org.ID, owner); err != nil {
				return err
			}
			if _, err := svc.ChangeRole(ctx, org.ID, tenancy.RoleOwner, owner, member, tenancy.RoleViewer); err != nil {
				return err
			}
			if _, err := svc.SetExtraPermissions(ctx, org.ID, tenancy.RoleOwner, member, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
				return err
			}
			if _, err := svc.HasExtraPermission(ctx, org.ID, member, tenancy.PermDevicesApprove); err != nil {
				return err
			}
			if err := svc.RemoveMember(ctx, org.ID, tenancy.RoleOwner, owner, member); err != nil {
				return err
			}
			_, err = svc.DeactivateUser(ctx, true, owner, member)
			return err
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 30 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
