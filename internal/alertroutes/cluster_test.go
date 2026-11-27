package alertroutes_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestMatchRoutesClusterScopes (backlog 3.133a, plan R10): existing
// routes match host alerts exactly as before and never an alert without a
// host, except the org catch-all; cluster routes match their cluster's
// alerts, a node's member alert included.
func TestMatchRoutesClusterScopes(t *testing.T) {
	host, cluster, otherCluster, grp := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	route := func(sc alertroutes.Scope, id *uuid.UUID) alertroutes.Route {
		return alertroutes.Route{
			ID: uuid.New(), Enabled: true, Scope: sc, ScopeID: id,
			Severities: []rules.State{rules.StateCrit}, Events: []alerts.EventKind{alerts.EventOpened},
		}
	}
	routes := map[string]alertroutes.Route{
		"org":          route(alertroutes.ScopeOrg, nil),
		"group":        route(alertroutes.ScopeMonitoringGroup, &grp),
		"host":         route(alertroutes.ScopeHost, &host),
		"clusters":     route(alertroutes.ScopeClusters, nil),
		"cluster":      route(alertroutes.ScopeCluster, &cluster),
		"otherCluster": route(alertroutes.ScopeCluster, &otherCluster),
	}
	subject := func(h, c uuid.UUID) alertroutes.Subject {
		return alertroutes.Subject{HostID: h, ClusterID: c, Severity: rules.StateCrit, Event: alerts.EventOpened}
	}
	tests := []struct {
		name string
		s    alertroutes.Subject
		want []string
	}{
		{"a host alert, as before", subject(host, uuid.Nil), []string{"org", "group", "host"}},
		{"a cluster alert", subject(uuid.Nil, cluster), []string{"org", "clusters", "cluster"}},
		{"a member alert on a node", subject(host, cluster), []string{"org", "group", "host", "clusters", "cluster"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := map[uuid.UUID]bool{}
			all := make([]alertroutes.Route, 0, len(routes))
			for _, r := range routes {
				all = append(all, r)
			}
			for _, r := range alertroutes.MatchRoutes(tc.s, []uuid.UUID{grp}, all) {
				got[r.ID] = true
			}
			if len(got) != len(tc.want) {
				t.Fatalf("matched %d routes, want %v", len(got), tc.want)
			}
			for _, name := range tc.want {
				if !got[routes[name].ID] {
					t.Fatalf("route %q did not match", name)
				}
			}
		})
	}
}

func TestValidateClusterScopes(t *testing.T) {
	id := uuid.New()
	base := alertroutes.Input{
		Name: "r", Enabled: true, Severities: []rules.State{rules.StateCrit},
		Events: []alerts.EventKind{alerts.EventOpened}, Channels: []uuid.UUID{uuid.New()},
	}
	for _, tc := range []struct {
		scope alertroutes.Scope
		id    *uuid.UUID
		ok    bool
	}{
		{alertroutes.ScopeClusters, nil, true},
		{alertroutes.ScopeClusters, &id, false},
		{alertroutes.ScopeCluster, &id, true},
		{alertroutes.ScopeCluster, nil, false},
	} {
		in := base
		in.Scope, in.ScopeID = tc.scope, tc.id
		err := alertroutes.Validate(in)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, alertroutes.ErrInvalidInput)) {
			t.Errorf("Validate(%s, target %v) = %v, want ok %v", tc.scope, tc.id != nil, err, tc.ok)
		}
	}
}

func seedVirtCluster(t *testing.T, d *db.DB, org uuid.UUID, name string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.Pool().Exec(context.Background(),
		`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', $3, $4)`,
		id, org, "sha256:"+id.String(), name); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestStoreScopeClusterRoundTrips(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	org := seedOrg(t, d)
	cluster := seedVirtCluster(t, d, org, "lab")
	ch := seedChannel(t, d, org)
	s := alertroutes.NewSQLStore(d)
	for _, in := range []alertroutes.Input{
		{Name: "one cluster", Scope: alertroutes.ScopeCluster, ScopeID: &cluster},
		{Name: "every cluster", Scope: alertroutes.ScopeClusters},
	} {
		in.Enabled, in.Severities, in.Events, in.Channels = true, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{ch}
		created, err := s.Create(ctx, org, uuid.New(), in, time.Now())
		if err != nil {
			t.Fatalf("Create %s: %v", in.Name, err)
		}
		got, err := s.Get(ctx, org, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Scope != in.Scope || (in.ScopeID == nil) != (got.ScopeID == nil) || (in.ScopeID != nil && *got.ScopeID != *in.ScopeID) {
			t.Fatalf("Get() = scope %s target %v, want %s %v", got.Scope, got.ScopeID, in.Scope, in.ScopeID)
		}
	}
	// A deleted cluster takes its route with it, as a deleted host does.
	if _, err := d.Pool().Exec(ctx, `DELETE FROM virt_clusters WHERE id = $1`, cluster); err != nil {
		t.Fatal(err)
	}
	routes, err := s.List(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 1 || routes[0].Scope != alertroutes.ScopeClusters {
		t.Fatalf("routes after the cluster's deletion = %+v, want only the every-cluster route", routes)
	}
}

// TestUndecidedEventsIncludeClusterAlerts: the follower reads a cluster
// alert's events — no host, named after its cluster — instead of dropping
// them on an inner join.
func TestUndecidedEventsIncludeClusterAlerts(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	org := seedOrg(t, d)
	cluster := seedVirtCluster(t, d, org, "lab")
	var alertID uuid.UUID
	if err := d.Pool().QueryRow(ctx, `INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', now(), 'crit', 'crit', now()) RETURNING id`, org, cluster).Scan(&alertID); err != nil {
		t.Fatal(err)
	}
	seedAlertEvent(t, d, org, alertID, "opened")
	tx := beginTx(t, d)
	got, err := alertroutes.NewSQLStore(d).UndecidedEvents(ctx, tx, org, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].HostID != uuid.Nil || got[0].ClusterID != cluster || got[0].HostName != "lab" {
		t.Fatalf("UndecidedEvents() = %+v, want the cluster alert's event named lab", got)
	}
}
