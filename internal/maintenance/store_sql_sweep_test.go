package maintenance_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/maintenance"
)

// TestWindowStoreSurvivesADatabaseFailureAtEveryStep fails each statement
// of a public maintenance window's life in turn
// (testdb.QueryFailer.Sweep), on the real store: it is created on a status
// page, read, listed, shown on the page, moved to another page and
// deleted. Each run is a fresh organization; every failed statement fails
// its call with the cause.
func TestWindowStoreSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := maintenance.NewSQLStore(d)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org, _ := seedHost(t, d, "maint-sweep-"+strconv.Itoa(n))
		pa, pb := seedPage(t, d, org, "sweep-a-"+strconv.Itoa(n), "A page"), seedPage(t, d, org, "sweep-b-"+strconv.Itoa(n), "B page")
		scoped := db.WithOrgScope(context.Background(), org)
		return func() error {
			w, err := st.Create(scoped, publicWindow(org, pa))
			if err != nil {
				return err
			}
			if _, err := st.Get(scoped, org, w.ID); err != nil {
				return err
			}
			if _, err := st.List(scoped, org); err != nil {
				return err
			}
			if _, err := st.PublicWindowsForPage(scoped, org, pa, *w.StartsAt); err != nil {
				return err
			}
			moved := w
			moved.Pages = []maintenance.PageRef{{ID: pb}}
			if _, err := st.Update(scoped, moved, w.Revision); err != nil {
				return err
			}
			return st.Delete(scoped, org, w.ID)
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
