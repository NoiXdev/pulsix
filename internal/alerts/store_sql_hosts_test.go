package alerts_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/maintenance"
)

// expandingMembership is fakeMembership plus GroupExpander: a group's
// members, counted.
type expandingMembership struct {
	*fakeMembership
	members map[uuid.UUID][]uuid.UUID
	expands int
}

func (e *expandingMembership) GroupMembers(_ context.Context, _, group uuid.UUID) ([]uuid.UUID, error) {
	e.expands++
	return e.members[group], nil
}

// hostsRig is the cluster rig (pve1..pve3, nodes of one cluster) plus a
// fourth host outside it, with windows of every target kind.
func hostsRig(t *testing.T) (r *clusterRig, all []uuid.UUID, groups []uuid.UUID) {
	t.Helper()
	r = newClusterRig(t)
	var zone uuid.UUID
	if err := r.d.Pool().QueryRow(context.Background(), `SELECT zone_id FROM hosts WHERE id = $1`, r.hosts["pve1"]).Scan(&zone); err != nil {
		t.Fatal(err)
	}
	lone := uuid.Must(uuid.NewV7())
	r.exec(t, `INSERT INTO hosts (id, org_id, zone_id, name, address) VALUES ($1, $2, $3, 'lone', '10.0.0.9')`, lone, r.org, zone)
	r.hosts["lone"] = lone
	before, after := r.now.Add(-time.Hour), r.now.Add(time.Hour)
	one := func(kind, col string, target any, reason string, starts, ends time.Time) {
		t.Helper()
		id := uuid.Must(uuid.NewV7())
		cols, vals := "", ""
		args := []any{id, r.org, "w" + id.String(), kind, starts, ends, reason}
		if col != "" {
			cols, vals = ", "+col, ", $8"
			args = append(args, target)
		}
		r.exec(t, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, starts_at, ends_at, reason`+cols+`)
			VALUES ($1, $2, $3, $4, $5, $6, $7`+vals+`)`, args...)
	}
	// An inventory parent with a child holding pve2: a window on the
	// parent covers pve2 through its ancestry.
	parent, child := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	r.exec(t, `INSERT INTO inventory_groups (id, org_id, name) VALUES ($1, $2, 'site')`, parent, r.org)
	r.exec(t, `INSERT INTO inventory_groups (id, org_id, name, parent_id) VALUES ($1, $2, 'rack', $3)`, child, r.org, parent)
	r.exec(t, `INSERT INTO inventory_memberships (group_id, host_id, org_id) VALUES ($1, $2, $3)`, child, r.hosts["pve2"], r.org)
	one("inventory_group", "group_id", parent, "maintenance", before, after)
	one("host", "host_id", r.hosts["pve3"], "maintenance", before, after)
	one("host", "host_id", lone, "silence", before, after)
	one("host", "host_id", r.hosts["pve1"], "maintenance", r.now.Add(-2*time.Hour), before) // over
	one("cluster", "cluster_id", r.cluster, "maintenance", before, after)
	one("org", "", nil, "maintenance", r.now.Add(time.Hour), r.now.Add(2*time.Hour)) // not yet
	one("org", "", nil, "maintenance", before, after)                                // active: every host, once (5A-2 re-review)
	// Daily 11:30–12:30 UTC, active at the rig's noon.
	recurringWindow(t, r.d, r.org, &lone, maintenance.ReasonMaintenance, "30 11 * * *", "UTC", time.Hour)
	db1, other := r.monitoringGroup(t, "db"), r.monitoringGroup(t, "other")
	r.groupWindow(t, db1, "maintenance", before, after)
	r.groupWindow(t, other, "maintenance", r.now.Add(time.Hour), r.now.Add(2*time.Hour)) // not yet
	return r, []uuid.UUID{r.hosts["pve1"], r.hosts["pve2"], r.hosts["pve3"], lone}, []uuid.UUID{db1, other}
}

// TestWindowsForHostsMatchesWindowsFor (status pages 5A-2 R16): the
// batched lookup answers every host exactly as the per-host one does,
// for every target kind, with or without the group expander.
func TestWindowsForHostsMatchesWindowsFor(t *testing.T) {
	r, all, groups := hostsRig(t)
	m := &fakeMembership{groups: map[uuid.UUID][]uuid.UUID{}}
	m.set(r.hosts["pve1"], groups[0])
	m.set(r.hosts["lone"], groups[0], groups[1])
	plain := alerts.NewSQLStore(r.d)
	plain.SetMonitoringGroups(m)
	expanding := alerts.NewSQLStore(r.d)
	ex := &expandingMembership{fakeMembership: m, members: map[uuid.UUID][]uuid.UUID{
		groups[0]: {r.hosts["pve1"], r.hosts["lone"], uuid.New()}, groups[1]: {r.hosts["lone"]},
	}}
	expanding.SetMonitoringGroups(ex)
	for name, st := range map[string]*alerts.SQLStore{"plain": plain, "expanding": expanding} {
		got, err := st.WindowsForHosts(context.Background(), r.org, all, r.now)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range all {
			want := windowIDs(t, plain, r.org, alerts.HostTarget(h), r.now)
			have := map[uuid.UUID]bool{}
			for _, o := range got[h] {
				if have[o.WindowID] {
					t.Fatalf("%s: window %s twice for host %s", name, o.WindowID, h)
				}
				have[o.WindowID] = true
			}
			if len(have) != len(want) {
				t.Fatalf("%s: host %s windows %v, per-host lookup %v", name, h, have, want)
			}
			for id := range want {
				if !have[id] {
					t.Fatalf("%s: host %s misses window %s", name, h, id)
				}
			}
			if len(want) == 0 {
				t.Fatalf("fixture: host %s has no window", h)
			}
		}
	}
	if ex.expands != 1 {
		t.Fatalf("the expander ran %d times, want once (one active group window)", ex.expands)
	}
	if got, err := plain.WindowsForHosts(context.Background(), r.org, nil, r.now); err != nil || len(got) != 0 {
		t.Fatalf("no hosts = %v, %v", got, err)
	}
}
