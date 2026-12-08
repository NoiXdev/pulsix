package items_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/items"
)

// TestItemStoreSurvivesADatabaseFailureAtEveryStep fails each statement of
// the item store's flow in turn (testdb.QueryFailer.Sweep): items are
// discovered on a host and read per host and per organization, a decision
// about one is made, read, listed, changed and deleted. Each run is a
// fresh organization; every failed statement fails its call with the
// cause.
func TestItemStoreSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := items.NewSQLStore(d)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org := seedOrg(t, d, "items-sweep-"+strconv.Itoa(n))
		host := seedHost(t, d, org, "items-sweep-h-"+strconv.Itoa(n))
		ctx := db.WithOrgScope(context.Background(), org)
		return func() error {
			if err := st.Discover(ctx, org, host, []items.Seen{{CheckKey: "disk", Name: "/var"}, {CheckKey: "disk", Name: "/srv"}}); err != nil {
				return err
			}
			if _, err := st.ItemsForHost(ctx, org, host); err != nil {
				return err
			}
			if _, err := st.ItemsForOrg(ctx, org, items.Filter{CheckKey: "disk"}); err != nil {
				return err
			}
			dec := decision(org, &host, items.ScopeHost)
			if err := st.CreateDecision(ctx, dec); err != nil {
				return err
			}
			if _, err := st.GetDecision(ctx, org, dec.ID); err != nil {
				return err
			}
			if _, err := st.Decisions(ctx, org, &host); err != nil {
				return err
			}
			if _, err := st.ListDecisions(ctx, org); err != nil {
				return err
			}
			dec.Note = "moved"
			if err := st.UpdateDecision(ctx, dec); err != nil {
				return err
			}
			return st.DeleteDecision(ctx, org, dec.ID)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 9 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
