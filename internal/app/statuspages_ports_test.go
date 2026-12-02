package app

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/statusweb"
)

type fakeWindows map[uuid.UUID][]maintenance.Occurrence

func (f fakeWindows) WindowsForHosts(_ context.Context, _ uuid.UUID, hosts []uuid.UUID, _ time.Time) (map[uuid.UUID][]maintenance.Occurrence, error) {
	out := map[uuid.UUID][]maintenance.Occurrence{}
	for _, h := range hosts {
		if occ, ok := f[h]; ok {
			out[h] = occ
		}
	}
	return out, nil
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

// TestStatusMaintenanceIsOneStatement (plan 5A-2 R16, 5A-1 finding 6):
// coverage for twenty servers under organization, host and
// monitoring-group windows costs one window statement and one group
// expansion, not one lookup per server.
func TestStatusMaintenanceIsOneStatement(t *testing.T) {
	ctx := context.Background()
	counter := newStmtCounter()
	d := testdb.OpenTraced(t, counter)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "sp-count", Name: "sp-count"})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	var hostIDs []uuid.UUID
	for i := range 20 {
		h, err := q.CreateHost(ctx, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "srv-" + strconv.Itoa(i), Facts: []byte(`{}`), Monitored: true})
		if err != nil {
			t.Fatal(err)
		}
		hostIDs = append(hostIDs, h.ID)
	}
	parts := NewAlertsAndChecks(d, hosts.NewService(hosts.NewSQLStore(d), time.Now))
	scoped := db.WithOrgScope(ctx, org.ID)
	group, err := parts.Checks.CreateGroup(scoped, org.ID, checks.GroupInput{Name: "half", Selector: ""})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hostIDs[:10] {
		if _, err := d.Pool().Exec(ctx, `INSERT INTO monitoring_group_hosts (org_id, group_id, host_id, mode) VALUES ($1, $2, $3, 'added')`, org.ID, group.ID, h); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	window := func(kind, col string, target any) {
		t.Helper()
		args := []any{uuid.Must(uuid.NewV7()), org.ID, kind, now.Add(-time.Hour), now.Add(time.Hour)}
		cols, vals := "", ""
		if col != "" {
			cols, vals, args = ", "+col, ", $6", append(args, target)
		}
		if _, err := d.Pool().Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, starts_at, ends_at`+cols+`)
			VALUES ($1, $2, $3 || '-' || $1::uuid::text, $3, $4, $5`+vals+`)`, args...); err != nil {
			t.Fatal(err)
		}
	}
	window("host", "host_id", hostIDs[15])
	window("monitoring_group", "monitoring_group_id", group.ID)
	cover := NewStatusMaintenance(parts.AlertsStore)
	var got map[uuid.UUID]bool
	counts, _ := counter.measure(func() {
		got, err = cover.HostsUnderMaintenance(scoped, org.ID, hostIDs, now)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 11 || !got[hostIDs[0]] || !got[hostIDs[15]] || got[hostIDs[12]] {
		t.Fatalf("covered = %v", got)
	}
	if counts["ListMaintenanceWindowsForHosts"] != 1 {
		t.Fatalf("window statements = %v, want ListMaintenanceWindowsForHosts once", counts)
	}
	window("org", "", nil)
	counts, _ = counter.measure(func() {
		got, err = cover.HostsUnderMaintenance(scoped, org.ID, hostIDs, now)
	})
	if err != nil || len(got) != 20 {
		t.Fatalf("under an organization window: %d covered, %v", len(got), err)
	}
	// One window read; the group expansion reads the groups and their
	// entries once, whatever the number of hosts — since backlog 4.1 fix
	// round 1 (M-2) from the cached resolve bundle, one generation read
	// (the org scope's begin, set_config and commit aside, in either case).
	work := 0
	for name, n := range counts {
		if !strings.EqualFold(name, "begin") && !strings.EqualFold(name, "commit") && !strings.HasPrefix(name, "SELECT set_config") {
			work += n
		}
	}
	if counts["ListMaintenanceWindowsForHosts"] != 1 || work > 3 {
		t.Fatalf("statements for 20 hosts = %d: %v", work, counts)
	}
}

// TestStatusHandlersOneDoor (plan 5A-2 R3): with its own listener the
// status pages are served there only, and the main listener refuses page
// hosts (plan 5C-2 R12); without, on the main listener only.
func TestStatusHandlersOneDoor(t *testing.T) {
	h := statusweb.New(statusweb.Deps{})
	if onMain, guard, separate := statusHandlers(":8446", h); onMain != nil || guard == nil || separate == nil {
		t.Fatalf("own listener: main %v, guard %v, separate %v", onMain, guard, separate)
	}
	if onMain, guard, separate := statusHandlers("", h); onMain == nil || guard != nil || separate != nil {
		t.Fatalf("no own listener: main %v, guard %v, separate %v", onMain, guard, separate)
	}
}
