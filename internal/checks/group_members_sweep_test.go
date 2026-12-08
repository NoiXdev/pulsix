package checks_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestGroupMembersSurviveADatabaseFailureAtEveryStep fails each statement
// of a monitoring group's member flow in turn (testdb.QueryFailer.Sweep),
// on the real store: a parent group and a child group are created, a host
// is added to the child and another excluded from it, the members are read
// every way the routes read them (members, the listing with sources, a
// preview of a typed selector, a preview of a new group under the parent,
// each member's groups), and the added host is removed again. Each run is
// a fresh organization; every failed statement fails its call with the
// cause.
func TestGroupMembersSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org := seedOrg(t, d, "members-sweep-"+strconv.Itoa(n))
		a := seedHost(t, d, org, "members-sweep-a-"+strconv.Itoa(n))
		b := seedHost(t, d, org, "members-sweep-b-"+strconv.Itoa(n))
		matcher := &fakeGroupMatcher{bySelector: map[string][]uuid.UUID{"role=db": {a, b}}}
		roster := &fakeHostRoster{monitored: map[uuid.UUID]bool{a: true, b: true}}
		svc := checks.NewService(checks.NewSQLStore(d), checks.WithMatcher(matcher), checks.WithHostRoster(roster))
		ctx := db.WithOrgScope(context.Background(), org)
		return func() error {
			parent, err := svc.CreateGroup(ctx, org, checks.GroupInput{Name: "all", Selector: "role=db"})
			if err != nil {
				return err
			}
			child, err := svc.CreateGroup(ctx, org, checks.GroupInput{Name: "db", Selector: "", ParentID: &parent.ID})
			if err != nil {
				return err
			}
			if _, _, err := svc.SetGroupMember(ctx, org, child.ID, a, checks.MemberAdded); err != nil {
				return err
			}
			if _, _, err := svc.SetGroupMember(ctx, org, parent.ID, b, checks.MemberExcluded); err != nil {
				return err
			}
			members, err := svc.GroupMembers(ctx, org, child.ID)
			if err != nil {
				return err
			}
			if len(members) != 1 || members[0] != a {
				return errors.New("the child's members are not the added host")
			}
			if _, err := svc.GroupHosts(ctx, org, parent.ID); err != nil {
				return err
			}
			if _, err := svc.PreviewGroup(ctx, org, child.ID, "role=db"); err != nil {
				return err
			}
			if _, err := svc.PreviewPlaced(ctx, org, checks.PlacedPreview{Selector: "role=db", ParentID: &parent.ID}); err != nil {
				return err
			}
			if _, err := svc.MemberGroups(ctx, org, parent.ID); err != nil {
				return err
			}
			return svc.RemoveGroupMember(ctx, org, child.ID, a)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 10 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
