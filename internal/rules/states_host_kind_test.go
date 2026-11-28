package rules_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestStateStoreHostStatesGroupByHostKind (backlog 3.59): the fleet's
// group filter evaluates a host.kind selector on the host's kind, and a
// group stored before host fields existed, naming a tag under host.,
// still filters by that tag instead of failing.
func TestStateStoreHostStatesGroupByHostKind(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "host-states-kind")
	_, server := seedZonedHost(t, d, org, "srv")
	_, client := seedZonedHost(t, d, org, "laptop")
	if _, err := d.Pool().Exec(context.Background(), `UPDATE hosts SET kind = 'client' WHERE id = $1`, client); err != nil {
		t.Fatal(err)
	}
	insertTag(t, d, org, server, "host.name", "legacy")
	now := time.Now().UTC().Truncate(time.Microsecond)
	insertHostState(t, d, org, server, rules.StateOK, 0, 0, 0, now, now)
	insertHostState(t, d, org, client, rules.StateOK, 0, 0, 0, now, now)

	group := func(name, sel string) uuid.UUID {
		t.Helper()
		g, err := gen.New(d.Pool()).CreateMonitoringGroup(context.Background(), gen.CreateMonitoringGroupParams{
			ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: name, Selector: sel,
		})
		if err != nil {
			t.Fatal(err)
		}
		return g.ID
	}
	st := rules.NewSQLStore(d)
	scoped := db.WithOrgScope(context.Background(), org)
	for _, c := range []struct {
		sel  string
		want uuid.UUID
	}{
		{"host.kind = client", client},
		{"host.kind != client", server},
		{"host.name = legacy", server},
	} {
		id := group(c.sel, c.sel)
		got, err := st.HostStates(scoped, org, rules.FleetFilter{GroupID: &id})
		if err != nil {
			t.Fatalf("%s: %v", c.sel, err)
		}
		if len(got) != 1 || got[0].HostID != c.want {
			t.Fatalf("%s: got %+v, want only %s", c.sel, got, c.want)
		}
	}
}
