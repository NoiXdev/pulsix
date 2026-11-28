package virt_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/virt"
)

// TestEmptiedClusterIsKeptWhileReferenced (backlog 3.133a fix round 1, I2):
// each way a cluster loses its last node — a rename, a standalone node
// joining a cluster, its nodes silent and swept, its check unassigned and
// swept — keeps a cluster an alert, a route or a window names (its open
// alerts closed stale, a 'closed' event each) and still deletes one
// nothing names. A node reporting the kept identity again reattaches.
func TestEmptiedClusterIsKeptWhileReferenced(t *testing.T) {
	type empty func(t *testing.T, s *virt.Service, org uuid.UUID, host uuid.UUID, runs runsOn, clock *time.Time)
	reinventory := func(identity, name string, standalone bool) empty {
		return func(t *testing.T, s *virt.Service, org uuid.UUID, host uuid.UUID, _ runsOn, _ *time.Time) {
			in := inv("pve1")
			in.Identity, in.Name, in.Standalone = identity, name, standalone
			if err := s.RecordInventory(ctx, org, host, in); err != nil {
				t.Fatal(err)
			}
		}
	}
	sweep := func(unassign bool) empty {
		return func(t *testing.T, s *virt.Service, _ uuid.UUID, host uuid.UUID, runs runsOn, clock *time.Time) {
			if unassign {
				delete(runs, host)
			} else {
				*clock = clock.Add(30 * 24 * time.Hour) // silent beyond the item expiry
			}
			if _, err := s.Sweep(ctx, 7*24*time.Hour); err != nil {
				t.Fatal(err)
			}
		}
	}
	paths := []struct {
		name      string
		reference string
		empty     empty
	}{
		{"rename", "alert", reinventory("sha256:aa/cluster:lab2", "lab2", false)},
		{"standalone joins a cluster", "route", reinventory("sha256:aa/cluster:big", "big", false)},
		{"nodes silent", "window", sweep(false)},
		{"check unassigned", "alert", sweep(true)},
	}
	for _, p := range paths {
		for _, referenced := range []bool{true, false} {
			t.Run(p.name+map[bool]string{true: " referenced", false: " unreferenced"}[referenced], func(t *testing.T) {
				d := testdb.Open(t)
				org, h := seed(t, d, "virt-kept", "pve1")
				clock := at0
				runs := runsOn{h["pve1"]: true}
				s := virt.NewService(virt.NewSQLStore(d), nil, runs, nil, virt.WithClock(func() time.Time { return clock }))
				first := inv("pve1")
				if p.name == "standalone joins a cluster" {
					first.Identity, first.Standalone = "sha256:aa/node:pve1", true
				}
				if err := s.RecordInventory(ctx, org, h["pve1"], first); err != nil {
					t.Fatal(err)
				}
				cluster := onlyCluster(t, s, org).ID
				var alertID uuid.UUID
				if referenced {
					alertID = reference(t, d, org, cluster, p.reference)
				}
				p.empty(t, s, org, h["pve1"], runs, &clock)

				var kept bool
				if err := d.Pool().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM virt_clusters WHERE id = $1)`, cluster).Scan(&kept); err != nil {
					t.Fatal(err)
				}
				if kept != referenced {
					t.Fatalf("cluster kept = %v, want %v", kept, referenced)
				}
				if !referenced {
					return
				}
				cs, err := s.ListClusters(db.WithOrgScope(ctx, org), org)
				if err != nil {
					t.Fatal(err)
				}
				var listed *virt.ClusterSummary
				for i := range cs {
					if cs[i].ID == cluster {
						listed = &cs[i]
					}
				}
				if listed == nil || listed.Nodes != 0 {
					t.Fatalf("kept cluster listed as %+v, want it with no nodes", listed)
				}
				if alertID != uuid.Nil {
					var reason string
					var events int
					var closedAt time.Time
					if err := d.Pool().QueryRow(ctx, `SELECT COALESCE(closed_reason, ''), closed_at,
						(SELECT count(*) FROM alert_events WHERE alert_id = $1 AND kind = 'closed') FROM alerts WHERE id = $1`, alertID).Scan(&reason, &closedAt, &events); err != nil {
						t.Fatal(err)
					}
					if reason != "stale" || events != 1 {
						t.Fatalf("open alert = %q with %d closed events, want stale and one", reason, events)
					}
					// Fix round 2: closed at the service's clock, not the wall clock.
					if !closedAt.Equal(clock.Truncate(time.Microsecond)) {
						t.Fatalf("closed at %s, want the service clock's %s", closedAt, clock)
					}
				}
				// The same identity again reuses the kept row.
				runs[h["pve1"]] = true
				clock = clock.Add(time.Minute)
				if err := s.RecordInventory(ctx, org, h["pve1"], first); err != nil {
					t.Fatal(err)
				}
				var nodeCluster uuid.UUID
				if err := d.Pool().QueryRow(ctx, `SELECT cluster_id FROM virt_nodes WHERE host_id = $1`, h["pve1"]).Scan(&nodeCluster); err != nil {
					t.Fatal(err)
				}
				if nodeCluster != cluster {
					t.Fatalf("the node came back on cluster %s, want the kept %s", nodeCluster, cluster)
				}
			})
		}
	}
}

// reference makes an alert (open), a route or a window name cluster; it
// returns the alert's id for an alert.
func reference(t *testing.T, d *db.DB, org, cluster uuid.UUID, kind string) uuid.UUID {
	t.Helper()
	switch kind {
	case "alert":
		var id uuid.UUID
		if err := d.Pool().QueryRow(ctx, `INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
			VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', now(), 'crit', 'crit', now()) RETURNING id`, org, cluster).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	case "route":
		if _, err := d.Pool().Exec(ctx, `INSERT INTO alert_routes (id, org_id, name, scope, scope_cluster_id, created_at, updated_at)
			VALUES (gen_random_uuid(), $1, 'lab', 'cluster', $2, now(), now())`, org, cluster); err != nil {
			t.Fatal(err)
		}
	case "window":
		if _, err := d.Pool().Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, cluster_id, starts_at, ends_at)
			VALUES (gen_random_uuid(), $1, 'lab', 'cluster', $2, now(), now() + interval '1 hour')`, org, cluster); err != nil {
			t.Fatal(err)
		}
	}
	return uuid.Nil
}

// TestDeleteCluster (fix round 2, R21): an operator deletes a cluster no
// node reports into, and its alerts, routes and windows go with it; a
// cluster a node still reports into is refused; another organization's
// cluster is not found.
func TestDeleteCluster(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-delete-cluster", "pve1")
	other, _ := seed(t, d, "virt-delete-cluster-other")
	clock := at0
	runs := runsOn{h["pve1"]: true}
	s := virt.NewService(virt.NewSQLStore(d), nil, runs, nil, virt.WithClock(func() time.Time { return clock }))
	if err := s.RecordInventory(ctx, org, h["pve1"], inv("pve1")); err != nil {
		t.Fatal(err)
	}
	cluster := onlyCluster(t, s, org).ID
	alertID := reference(t, d, org, cluster, "alert")
	reference(t, d, org, cluster, "route")
	reference(t, d, org, cluster, "window")

	if err := s.DeleteCluster(ctx, org, cluster); !errors.Is(err, virt.ErrClusterReporting) {
		t.Fatalf("deleting a reporting cluster = %v, want ErrClusterReporting", err)
	}
	delete(runs, h["pve1"])
	if _, err := s.Sweep(ctx, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCluster(ctx, other, cluster); !errors.Is(err, virt.ErrNotFound) {
		t.Fatalf("another organization's delete = %v, want ErrNotFound", err)
	}
	if err := s.DeleteCluster(ctx, org, cluster); err != nil {
		t.Fatalf("delete: %v", err)
	}
	for table, col := range map[string]string{"virt_clusters": "id", "alerts": "cluster_id", "alert_routes": "scope_cluster_id", "maintenance_windows": "cluster_id"} {
		var n int
		if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+col+` = $1`, cluster).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rows left = %d, %v", table, n, err)
		}
	}
	_ = alertID
	if err := s.DeleteCluster(ctx, org, cluster); !errors.Is(err, virt.ErrNotFound) {
		t.Fatalf("deleting again = %v, want ErrNotFound", err)
	}
}
