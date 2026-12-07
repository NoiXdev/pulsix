package alertroutes_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestStoreNamesEveryFailingStatement: each statement of a route's
// create, update and reads fails in turn (testdb.QueryFailer); the call
// answers behind the failing step's own wrap text and the route is as it
// was afterwards.
func TestStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org := seedOrg(t, d)
	ch, other := seedChannel(t, d, org), seedChannel(t, d, org)
	s := alertroutes.NewSQLStore(d)
	ctx := context.Background()
	in := alertroutes.Input{
		Name: "steps", Enabled: true, Scope: alertroutes.ScopeOrg,
		Severities:   []rules.State{rules.StateWarn, rules.StateCrit},
		Events:       []alerts.EventKind{alerts.EventOpened},
		Channels:     []uuid.UUID{ch},
		Window:       &alertroutes.Window{Cron: "0 8 * * 1-5", Duration: 10 * time.Hour, Timezone: "UTC"},
		Breakthrough: []rules.State{rules.StateCrit},
		Steps:        []alertroutes.Step{{Position: 1, Delay: 5 * time.Minute, ChannelIDs: []uuid.UUID{other}}},
	}
	route, err := s.Create(ctx, org, uuid.New(), in, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	create := func() error {
		x := in
		x.Name = "another"
		_, err := s.Create(ctx, org, uuid.New(), x, time.Now())
		return err
	}
	update := func() error {
		x := in
		x.Name = "renamed"
		_, err := s.Update(ctx, org, route.ID, route.Revision, x, time.Now())
		return err
	}
	get := func() error { _, err := s.Get(ctx, org, route.ID); return err }
	list := func() error { _, err := s.List(ctx, org); return err }
	listEnabled := func() error {
		tx, err := d.Begin(db.WithOrgScope(ctx, org))
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck // a read; nothing to keep
		_, err = s.ListEnabled(ctx, tx, org)
		return err
	}

	type step struct{ query, want string }
	writes := []step{
		{"DeleteRouteSeverities", "delete route severities: "},
		{"InsertRouteSeverities", "insert route severities: "},
		{"DeleteRouteEvents", "delete route events: "},
		{"InsertRouteEvents", "insert route events: "},
		{"DeleteRouteChannels", "delete route channels: "},
		{"DeleteRouteBreakthroughSeverities", "delete route breakthrough severities: "},
		{"InsertRouteBreakthroughSeverities", "insert route breakthrough severities: "},
		{"DeleteRouteSteps", "delete route steps: "},
		{"InsertRouteStep", "insert route step "},
		{"InsertRouteStepChannels", "insert route step "},
	}
	reads := []step{
		{"ListRouteSelections", "list route selections: "},
		{"ListRouteBreakthroughSeverities", "list route breakthrough severities: "},
		{"ListEscalationStepsForRoutes", "list route steps: "},
	}
	type tc struct {
		name, query, want string
		call              func() error
	}
	var cases []tc
	for _, w := range append(append([]step{}, writes...), reads...) {
		cases = append(cases, tc{"create/" + w.query, w.query, w.want, create}, tc{"update/" + w.query, w.query, w.want, update})
	}
	cases = append(cases, tc{"update/GetAlertRoute", "GetAlertRoute", "re-read updated route: ", update})
	for _, r := range reads {
		cases = append(cases, tc{"get/" + r.query, r.query, r.want, get}, tc{"list/" + r.query, r.query, r.want, list}, tc{"enabled/" + r.query, r.query, r.want, listEnabled})
	}
	cases = append(cases, tc{"enabled/ListAlertRoutes", "ListAlertRoutes", "list enabled routes: ", listEnabled})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := c.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	routes, err := s.List(ctx, org)
	if err != nil || len(routes) != 1 || routes[0].Name != "steps" || routes[0].Revision != route.Revision || len(routes[0].Steps) != 1 {
		t.Fatalf("routes after the failures = %+v, %v; want the one, unchanged", routes, err)
	}
}
