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
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
)

type fakeWindows map[uuid.UUID][]maintenance.Occurrence

func (f fakeWindows) WindowsFor(_ context.Context, _ uuid.UUID, t alerts.MuteTarget, _ time.Time) ([]maintenance.Occurrence, error) {
	return f[t.HostID], nil
}

// TestMaintenanceCoverIgnoresSilence: only maintenance windows put a
// status component under maintenance (plan R10).
func TestMaintenanceCoverIgnoresSilence(t *testing.T) {
	worked, silenced, idle := uuid.New(), uuid.New(), uuid.New()
	cover := NewStatusMaintenance(fakeWindows{
		worked:   {{Reason: maintenance.ReasonSilence}, {Reason: maintenance.ReasonMaintenance}},
		silenced: {{Reason: maintenance.ReasonSilence}},
	})
	got, err := cover.HostsUnderMaintenance(context.Background(), uuid.New(), []uuid.UUID{worked, silenced, idle}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !got[worked] || got[silenced] || got[idle] {
		t.Fatalf("covered = %v", got)
	}
}

// TestStatusPagesWiring: the service NewStatusPages builds resolves a
// monitoring group's members through the checks service and maintenance
// through the alerts store, so an organization-wide window puts a group
// of servers under maintenance in the preview.
func TestStatusPagesWiring(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "sp-wire", Name: "sp-wire"})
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
	now := time.Now().UTC()
	if _, err := d.Pool().Exec(ctx, `INSERT INTO check_host_states (org_id, host_id, state, since, evaluated_at) VALUES ($1, $2, 'crit', $3, $3)`, org.ID, host.ID, now); err != nil {
		t.Fatal(err)
	}
	svc := NewStatusPages(d, parts.Checks, parts.AlertsStore, statuspages.Addresses{BaseURL: "https://pulsix.example"})
	page, err := svc.CreatePage(scoped, org.ID, statuspages.PageInput{Name: "Status", Slug: "sp-wire"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := svc.CreateComponent(scoped, org.ID, page.ID, statuspages.ComponentInput{
		DisplayName: "Databases", Target: statuspages.Target{Kind: statuspages.TargetGroup, GroupID: group.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	state := func() statuspages.State {
		t.Helper()
		pv, err := svc.Preview(scoped, org.ID, page.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, cs := range pv.Components {
			if cs.ID == c.ID {
				return cs.State
			}
		}
		t.Fatal("the preview leaves the component out")
		return ""
	}
	if got := state(); got != statuspages.StateOutage {
		t.Fatalf("group of a crit server = %q, want outage", got)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, starts_at, ends_at)
		VALUES ($1, $2, 'patch day', 'org', $3, $4)`, uuid.Must(uuid.NewV7()), org.ID, now.Add(-time.Hour), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != statuspages.StateMaintenance {
		t.Fatalf("group under an organization window = %q, want maintenance", got)
	}
}
