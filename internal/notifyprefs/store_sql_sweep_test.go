package notifyprefs_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestStoreReportsADatabaseFailureAtEveryStep fails each statement of the
// notification settings store's reads and its installation seeding in
// turn (testdb.QueryFailer.SweepEach), over one person who is a member of
// an organization with a monitoring group and a setting of each layer:
// every failure reaches the caller with its cause.
func TestStoreReportsADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	f := fixture{t, d}
	org, user := f.org("prefs-sweep"), f.user("prefs-sweep@example.test")
	f.member(org, user, "operator")
	group := f.group(org, "db", 1)
	st := notifyprefs.NewSQLStore(d)
	cell := notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindInApp}
	for _, r := range []notifyprefs.Rule{
		{Layer: notifyprefs.LayerUser, UserID: user, Cell: cell, Enabled: true},
		{Layer: notifyprefs.LayerOrg, OrgID: org, Cell: cell, Enabled: false},
		{Layer: notifyprefs.LayerUserGroup, OrgID: org, UserID: user, GroupID: group, Cell: cell, Enabled: true},
	} {
		if err := st.Put(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	scoped := db.WithOrgScope(context.Background(), org)
	steps := failer.SweepEach(t, map[string]func() error{
		"for a person": func() error { _, err := st.ForUser(context.Background(), user); return err },
		"memberships":  func() error { _, err := st.Memberships(context.Background(), user); return err },
		"groups":       func() error { _, err := st.Groups(context.Background(), []uuid.UUID{org}); return err },
		"one group":    func() error { _, err := st.Group(scoped, org, group); return err },
		"defaults":     func() error { _, err := st.Defaults(scoped, org); return err },
		"for an organization": func() error {
			_, err := notifyprefs.LoadForOrg(scoped, gen.New(d), org)
			return err
		},
		"installation seed": func() error {
			return st.SeedInstallation(context.Background(), []notifyprefs.Rule{{Layer: notifyprefs.LayerInstallation, Cell: cell, Enabled: true}})
		},
	})
	// The statements each call runs: the scoped reads include their
	// transaction's begin, binding and commit.
	want := map[string]int{"for a person": 1, "memberships": 1, "groups": 1, "one group": 4, "defaults": 5, "for an organization": 5, "installation seed": 1}
	for name, n := range steps {
		if n != want[name] {
			t.Errorf("%s ran %d statements, want %d; the scenario changed", name, n, want[name])
		}
	}
}
