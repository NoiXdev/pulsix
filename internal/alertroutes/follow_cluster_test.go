package alertroutes_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/rules"
)

// openClusterAlert opens a crit cluster alert without a host on a new
// cluster "lab" of the fixture's organization, with its opened event.
func (e *followEnv) openClusterAlert() (alertID, cluster uuid.UUID) {
	e.t.Helper()
	ctx := context.Background()
	cluster = seedVirtCluster(e.t, e.d, e.org, "lab")
	if err := e.d.Pool().QueryRow(ctx, `
		INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', $3, 'crit', 'crit', $3) RETURNING id`,
		e.org, cluster, e.clock.Now()).Scan(&alertID); err != nil {
		e.t.Fatalf("open cluster alert: %v", err)
	}
	if _, err := e.d.Pool().Exec(ctx, `INSERT INTO alert_events (org_id, alert_id, at, kind, payload) VALUES ($1, $2, $3, 'opened', '{}'::jsonb)`,
		e.org, alertID, e.clock.Now()); err != nil {
		e.t.Fatalf("open cluster alert event: %v", err)
	}
	return alertID, cluster
}

// TestFollowerDeliversAClusterAlert (backlog 3.133a fix round 1, M4): a
// cluster alert reaches an org route end to end — named after its
// cluster, carrying its id, linking to its page — and a host route does
// not take it.
func TestFollowerDeliversAClusterAlert(t *testing.T) {
	env := newFollowEnv(t)
	alertID, cluster := env.openClusterAlert()
	env.route(alertroutes.ScopeOrg, nil, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{env.channel})
	other := seedChannel(t, env.d, env.org)
	env.route(alertroutes.ScopeHost, &env.host, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{other})

	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if env.enq.count() != 1 || len(env.enq.calls[0].channels) != 1 || env.enq.calls[0].channels[0] != env.channel {
		t.Fatalf("enqueued %+v, want one message to the org route's channel only", env.enq.calls)
	}
	it := env.enq.events[0].Alerts.Items[0]
	if it.AlertID != alertID || it.HostID != uuid.Nil || it.HostName != "lab" || it.ClusterID == nil || *it.ClusterID != cluster ||
		!strings.HasSuffix(it.URL, "/clusters/"+cluster.String()) {
		t.Fatalf("item = %+v", it)
	}
	if got := env.ledgerState(); got != alertroutes.StateSent {
		t.Fatalf("ledger = %q, want sent", got)
	}
}

// TestFollowerHoldsAClusterAlertInItsWindow: a window on the cluster
// suppresses its alert through the alert's mute target.
func TestFollowerHoldsAClusterAlertInItsWindow(t *testing.T) {
	env := newFollowEnv(t)
	_, cluster := env.openClusterAlert()
	env.route(alertroutes.ScopeClusters, nil, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{env.channel})
	if _, err := env.d.Pool().Exec(context.Background(), `INSERT INTO maintenance_windows (id, org_id, name, target_kind, cluster_id, starts_at, ends_at, created_at, updated_at)
		VALUES (gen_random_uuid(), $1, 'lab', 'cluster', $2, $3, $4, $3, $3)`,
		env.org, cluster, env.clock.Now().Add(-time.Hour), env.clock.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if env.enq.count() != 0 || env.ledgerState() != alertroutes.StateSuppressed {
		t.Fatalf("enqueued %d, ledger %q; want held as suppressed", env.enq.count(), env.ledgerState())
	}
}

// TestEscalationReachesAClusterAlert: a cluster alert climbs an org
// route's ladder like a host alert, and the rung's message names the
// cluster.
func TestEscalationReachesAClusterAlert(t *testing.T) {
	env := newFollowEnv(t)
	_, cluster := env.openClusterAlert()
	route := env.routeWithSteps([]alertroutes.Step{{Position: 1, Delay: 5 * time.Minute, ChannelIDs: []uuid.UUID{env.channel}}})
	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	env.clock.advance(5 * time.Minute)
	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n := env.deliveriesTo(route, 1); n != 1 {
		t.Fatalf("rung 1 fired %d time(s), want 1", n)
	}
	last := env.enq.events[len(env.enq.events)-1].Alerts.Items[0]
	if last.Event != "escalated" || last.HostName != "lab" || last.ClusterID == nil || *last.ClusterID != cluster ||
		!strings.HasSuffix(last.URL, "/clusters/"+cluster.String()) {
		t.Fatalf("escalation item = %+v", last)
	}
}

// TestHostRouteHearsItsStandaloneNodesClusterAlerts (fix round 1, M5): a
// standalone node is a cluster of one, so a host route covering the node
// also delivers the node's guest alerts; a multi-node cluster's alerts
// stay with org and cluster routes.
func TestHostRouteHearsItsStandaloneNodesClusterAlerts(t *testing.T) {
	env := newFollowEnv(t)
	_, cluster := env.openClusterAlert()
	ctx := context.Background()
	if _, err := env.d.Pool().Exec(ctx, `UPDATE virt_clusters SET standalone = true WHERE id = $1`, cluster); err != nil {
		t.Fatal(err)
	}
	if _, err := env.d.Pool().Exec(ctx, `INSERT INTO virt_nodes (host_id, org_id, cluster_id, name, check_key, reported_at) VALUES ($1, $2, $3, 'pve1', 'proxmox', now())`,
		env.host, env.org, cluster); err != nil {
		t.Fatal(err)
	}
	env.route(alertroutes.ScopeHost, &env.host, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{env.channel})
	if err := env.follower.Tick(ctx, env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if env.enq.count() != 1 {
		t.Fatalf("enqueued %d, want the standalone node's host route to deliver", env.enq.count())
	}

	if _, err := env.d.Pool().Exec(ctx, `UPDATE virt_clusters SET standalone = false WHERE id = $1`, cluster); err != nil {
		t.Fatal(err)
	}
	env.openClusterAlertOn(cluster, "member/pve9")
	if err := env.follower.Tick(ctx, env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if env.enq.count() != 1 {
		t.Fatalf("enqueued %d, want a clustered node's host route to stay silent", env.enq.count())
	}
}

// openClusterAlertOn opens another crit cluster alert on cluster's item.
func (e *followEnv) openClusterAlertOn(cluster uuid.UUID, item string) {
	e.t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	if err := e.d.Pool().QueryRow(ctx, `
		INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, 'tuple', 'proxmox', $3, 'pve.online', $4, 'crit', 'crit', $4) RETURNING id`,
		e.org, cluster, item, e.clock.Now()).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.d.Pool().Exec(ctx, `INSERT INTO alert_events (org_id, alert_id, at, kind, payload) VALUES ($1, $2, $3, 'opened', '{}'::jsonb)`,
		e.org, id, e.clock.Now()); err != nil {
		e.t.Fatal(err)
	}
}
