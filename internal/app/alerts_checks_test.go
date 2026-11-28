package app

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestAlertsAndChecksMuteThroughMonitoringGroups (backlog 4.13 fix round
// 1): the alert store Build and the API test server both take from
// NewAlertsAndChecks resolves a monitoring-group window through the
// group's selector, through the resolve cache, so neither can lose the
// wiring without this test failing. A tag write moves the token and is
// seen by the next lookup.
func TestAlertsAndChecksMuteThroughMonitoringGroups(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "mg-mute", Name: "mg-mute"})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := q.CreateHost(ctx, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "db-1", Facts: []byte(`{}`), Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: host.ID, OrgID: org.ID, Key: "role", Value: "db", Source: "manual"}); err != nil {
		t.Fatal(err)
	}

	parts := NewAlertsAndChecks(d, hosts.NewService(hosts.NewSQLStore(d), time.Now))
	scoped := db.WithOrgScope(ctx, org.ID)
	group, err := parts.Checks.CreateGroup(scoped, org.ID, checks.GroupInput{Name: "databases", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	win := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, monitoring_group_id, starts_at, ends_at, reason)
		VALUES ($1, $2, 'db silence', 'monitoring_group', $3, $4, $5, 'silence')`, win, org.ID, group.ID, now.Add(-time.Hour), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	covered := func() bool {
		t.Helper()
		occs, err := parts.AlertsStore.WindowsFor(scoped, org.ID, alerts.HostTarget(host.ID), now)
		if err != nil {
			t.Fatal(err)
		}
		return len(occs) == 1 && occs[0].WindowID == win
	}
	if !covered() {
		t.Fatal("the group's window does not cover a host its selector matches")
	}
	if _, err := d.Pool().Exec(ctx, `DELETE FROM host_tags WHERE host_id = $1`, host.ID); err != nil {
		t.Fatal(err)
	}
	if covered() {
		t.Fatal("the window still covers the host after its tag was removed")
	}
}
