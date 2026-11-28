package alerts_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/paging"
	"github.com/noixdev/pulsix/internal/rules"
)

// clusterRig is one organization with a three-node cluster (pve1..pve3,
// one host each, check key "proxmox") and the alerts service on it.
type clusterRig struct {
	d       *db.DB
	org     uuid.UUID
	cluster uuid.UUID
	hosts   map[string]uuid.UUID
	svc     *alerts.Service
	now     time.Time
}

func newClusterRig(t *testing.T) *clusterRig {
	t.Helper()
	d := testdb.Open(t)
	org, first := seedHost(t, d)
	r := &clusterRig{d: d, org: org, hosts: map[string]uuid.UUID{"pve1": first},
		now: time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)}
	r.cluster = seedCluster(t, d, org, "lab")
	q := gen.New(d.Pool())
	var zone uuid.UUID
	if err := d.Pool().QueryRow(context.Background(), `SELECT zone_id FROM hosts WHERE id = $1`, first).Scan(&zone); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pve2", "pve3"} {
		h, err := q.CreateHost(context.Background(), gen.CreateHostParams{
			ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, Name: name, Facts: []byte(`{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		r.hosts[name] = h.ID
	}
	for name, h := range r.hosts {
		r.exec(t, `INSERT INTO virt_nodes (host_id, org_id, cluster_id, name, check_key, reported_at) VALUES ($1, $2, $3, $4, 'proxmox', now())`,
			h, org, r.cluster, name)
	}
	r.exec(t, `INSERT INTO virt_storages (node_host_id, name, org_id, type, shared, active) VALUES ($1, 'nfs', $2, 'nfs', true, true), ($1, 'local', $2, 'dir', false, true)`,
		r.hosts["pve1"], org)
	r.svc = alerts.NewService(alerts.NewSQLStore(d), func() time.Time { return r.now })
	return r
}

func (r *clusterRig) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := r.d.Pool().Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%.60s: %v", sql, err)
	}
}

// state writes node's check_states row of (item, metric) and returns the
// TupleState its evaluation hands the alert sink.
func (r *clusterRig) state(t *testing.T, node, item, metric string, st rules.State, value float64) rules.TupleState {
	t.Helper()
	r.exec(t, `
		INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, last_value, evaluated_at)
		VALUES ($1, $2, 'proxmox', $3, $4, $5, $6, $7, $6)
		ON CONFLICT (host_id, check_key, item, metric, vantage) DO UPDATE
		SET state = excluded.state, since = excluded.since, last_value = excluded.last_value, evaluated_at = excluded.evaluated_at`,
		r.org, r.hosts[node], item, metric, string(st), r.now, value)
	return rules.TupleState{
		Tuple: rules.Tuple{CheckKey: "proxmox", Item: item, Metric: metric},
		State: st, Since: r.now, LastValue: &value, EvaluatedAt: r.now,
	}
}

// apply runs node's evaluation through the alert sink in its own tx.
func (r *clusterRig) apply(t *testing.T, node string, states ...rules.TupleState) {
	t.Helper()
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, r.d.Pool(), func(tx pgx.Tx) error {
		return r.svc.Apply(ctx, tx, rules.AlertInput{
			OrgID: r.org, HostID: r.hosts[node], At: r.now, States: states,
			Host: rules.HostState{State: rules.StateOK, Since: r.now},
		})
	})
	if err != nil {
		t.Fatalf("apply %s: %v", node, err)
	}
}

type alertSummary struct {
	id         uuid.UUID
	host       *uuid.UUID
	cluster    *uuid.UUID
	item       string
	severity   string
	closed     *string
	detail     string
	unreported *time.Time
}

func (r *clusterRig) alerts(t *testing.T) []alertSummary {
	t.Helper()
	rows, err := r.d.Pool().Query(context.Background(), `
		SELECT id, host_id, cluster_id, item, severity, closed_reason, COALESCE(detail, ''), unreported_since
		FROM alerts WHERE org_id = $1 ORDER BY opened_at, item`, r.org)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []alertSummary
	for rows.Next() {
		var a alertSummary
		if err := rows.Scan(&a.id, &a.host, &a.cluster, &a.item, &a.severity, &a.closed, &a.detail, &a.unreported); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func TestApplyMergesClusterTuplesAcrossNodes(t *testing.T) {
	r := newClusterRig(t)
	a := r.state(t, "pve1", "cluster", "pve.quorate", rules.StateCrit, 0)
	b := r.state(t, "pve2", "cluster", "pve.quorate", rules.StateCrit, 0)
	c := r.state(t, "pve3", "cluster", "pve.quorate", rules.StateOK, 1)
	r.apply(t, "pve1", a)
	r.apply(t, "pve2", b)
	r.apply(t, "pve3", c)

	got := r.alerts(t)
	if len(got) != 1 {
		t.Fatalf("alerts = %+v, want exactly one for the cluster", got)
	}
	if got[0].host != nil || got[0].cluster == nil || *got[0].cluster != r.cluster || got[0].severity != "crit" || got[0].closed != nil {
		t.Fatalf("alert = %+v, want an open crit cluster alert without a host", got[0])
	}
	if got[0].detail != "pve1: crit (0) · pve2: crit (0) · pve3: ok (1)" {
		t.Fatalf("detail = %q", got[0].detail)
	}

	r.now = r.now.Add(time.Minute)
	r.apply(t, "pve1", r.state(t, "pve1", "cluster", "pve.quorate", rules.StateOK, 1))
	if got := r.alerts(t); got[0].closed != nil {
		t.Fatalf("closed while pve2 still reports no quorum: %+v", got[0])
	}
	r.apply(t, "pve2", r.state(t, "pve2", "cluster", "pve.quorate", rules.StateOK, 1))
	if got := r.alerts(t); got[0].closed == nil || *got[0].closed != "resolved" {
		t.Fatalf("alert = %+v, want resolved once every node reports quorum", got[0])
	}
}

func TestApplyKeepsNodeTuplesOnTheHost(t *testing.T) {
	r := newClusterRig(t)
	local := r.state(t, "pve1", "storage/local", "pve.used_pct", rules.StateCrit, 97)
	inactive := r.state(t, "pve1", "storage/nfs", "pve.active", rules.StateCrit, 0)
	shared := r.state(t, "pve1", "storage/nfs", "pve.used_pct", rules.StateWarn, 88)
	r.apply(t, "pve1", local, inactive, shared)
	got := r.alerts(t)
	if len(got) != 3 {
		t.Fatalf("alerts = %+v, want three", got)
	}
	for _, a := range got {
		onHost := a.host != nil && *a.host == r.hosts["pve1"] && a.cluster == nil
		onCluster := a.host == nil && a.cluster != nil
		switch {
		case a.item == "storage/local" && !onHost, a.severity == "crit" && a.item == "storage/nfs" && !onHost:
			t.Fatalf("%+v should be the node's own alert", a)
		case a.severity == "warn" && !onCluster:
			t.Fatalf("%+v should be the cluster's alert", a)
		}
	}
}

func TestApplyMemberOfflineLandsOnTheOfflineNode(t *testing.T) {
	r := newClusterRig(t)
	r.apply(t, "pve1", r.state(t, "pve1", "member/pve3", "pve.online", rules.StateCrit, 0))
	r.apply(t, "pve2", r.state(t, "pve2", "member/pve3", "pve.online", rules.StateCrit, 0))
	got := r.alerts(t)
	if len(got) != 1 || got[0].host == nil || *got[0].host != r.hosts["pve3"] || got[0].cluster == nil {
		t.Fatalf("alerts = %+v, want one on pve3's host carrying the cluster", got)
	}
	// pve3's own evaluation leaves the member alert to the cluster pass.
	r.apply(t, "pve3")
	if got := r.alerts(t); got[0].closed != nil {
		t.Fatalf("pve3's own evaluation closed the member alert: %+v", got[0])
	}
}

func TestApplyGuestAlertSurvivesMigration(t *testing.T) {
	r := newClusterRig(t)
	r.apply(t, "pve1", r.state(t, "pve1", "qemu/100", "pve.backup_age_seconds", rules.StateWarn, 300000))
	first := r.alerts(t)
	if len(first) != 1 {
		t.Fatalf("alerts = %+v, want one", first)
	}

	// pve1 forgets the guest (its inventory no longer lists it).
	r.exec(t, `DELETE FROM check_states WHERE host_id = $1 AND item = 'qemu/100'`, r.hosts["pve1"])
	r.now = r.now.Add(30 * time.Second)
	r.apply(t, "pve1")
	got := r.alerts(t)
	if got[0].closed != nil || got[0].unreported == nil {
		t.Fatalf("alert = %+v, want open and marked unreported", got[0])
	}

	// pve2 reports it a minute later: same alert, mark cleared.
	r.now = r.now.Add(time.Minute)
	r.apply(t, "pve2", r.state(t, "pve2", "qemu/100", "pve.backup_age_seconds", rules.StateWarn, 300090))
	got = r.alerts(t)
	if len(got) != 1 || got[0].id != first[0].id || got[0].closed != nil || got[0].unreported != nil {
		t.Fatalf("alerts = %+v, want the same alert open and reported again", got)
	}

	// The guest is deleted: the alert closes stale after the grace.
	r.exec(t, `DELETE FROM check_states WHERE item = 'qemu/100'`)
	r.apply(t, "pve2")
	r.now = r.now.Add(9 * time.Minute)
	r.apply(t, "pve3")
	if got := r.alerts(t); got[0].closed != nil {
		t.Fatalf("closed within the grace: %+v", got[0])
	}
	r.now = r.now.Add(time.Minute)
	r.apply(t, "pve3")
	if got := r.alerts(t); got[0].closed == nil || *got[0].closed != "stale" {
		t.Fatalf("alert = %+v, want closed stale after the grace", got[0])
	}
}

func TestApplyWaitsForTheInventory(t *testing.T) {
	r := newClusterRig(t)
	r.exec(t, `DELETE FROM virt_nodes WHERE host_id = $1`, r.hosts["pve1"])
	r.apply(t, "pve1", r.state(t, "pve1", "qemu/100", "pve.status", rules.StateCrit, 0))
	if got := r.alerts(t); len(got) != 0 {
		t.Fatalf("alerts = %+v, want none before the host is a node", got)
	}
}

func TestSweepAndForgetLeaveClusterAlerts(t *testing.T) {
	r := newClusterRig(t)
	r.apply(t, "pve1", r.state(t, "pve1", "member/pve2", "pve.online", rules.StateCrit, 0))
	r.apply(t, "pve1", r.state(t, "pve1", "cluster", "pve.quorate", rules.StateCrit, 0))
	if err := r.svc.Sweep(context.Background(), r.now); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, r.d.Pool(), func(tx pgx.Tx) error {
		_, err := r.svc.CloseForgotten(ctx, tx, r.org, r.hosts["pve2"], alerts.MergedCheckKey, "member/pve2", r.now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, a := range r.alerts(t) {
		if a.closed != nil {
			t.Fatalf("%+v closed by the sweep or a forget", a)
		}
	}
}

func TestReportersOfAClusterAlert(t *testing.T) {
	r := newClusterRig(t)
	r.apply(t, "pve1", r.state(t, "pve1", "cluster", "pve.quorate", rules.StateCrit, 0))
	r.state(t, "pve2", "cluster", "pve.quorate", rules.StateOK, 1)
	d, err := r.svc.Get(db.WithOrgScope(context.Background(), r.org), r.org, r.alerts(t)[0].id)
	if err != nil {
		t.Fatal(err)
	}
	if d.ClusterName != "lab" || len(d.Reporters) != 2 || d.Reporters[0].Node != "pve1" || d.Reporters[1].State != rules.StateOK {
		t.Fatalf("detail = cluster %q, reporters %+v", d.ClusterName, d.Reporters)
	}
	if !strings.Contains(d.Detail, "pve1: crit") {
		t.Fatalf("detail text = %q", d.Detail)
	}
}

// clusterWindow adds a one-off maintenance window covering the cluster or
// a host around r.now.
func (r *clusterRig) window(t *testing.T, kind string, target uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	col := map[string]string{"cluster": "cluster_id", "host": "host_id"}[kind]
	r.exec(t, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, `+col+`, starts_at, ends_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, r.org, kind+id.String(), kind, target, r.now.Add(-time.Hour), r.now.Add(time.Hour))
	return id
}

func windowIDs(t *testing.T, st *alerts.SQLStore, org uuid.UUID, target alerts.MuteTarget, now time.Time) map[uuid.UUID]bool {
	t.Helper()
	got, err := st.WindowsFor(context.Background(), org, target, now)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, o := range got {
		ids[o.WindowID] = true
	}
	return ids
}

// TestWindowsForGuestFollowsItsNode: a guest's cluster alert is muted by
// a window on the cluster and by one on the node the guest is on now, not
// by another node's (spec "Cluster alerts").
func TestWindowsForGuestFollowsItsNode(t *testing.T) {
	r := newClusterRig(t)
	st := alerts.NewSQLStore(r.d)
	r.exec(t, `INSERT INTO virt_guests (cluster_id, guest_id, org_id, node_host_id, type, name, status, should_run, reported_at)
		VALUES ($1, '100', $2, $3, 'qemu', 'web', 'running', true, now())`, r.cluster, r.org, r.hosts["pve2"])
	clusterWin := r.window(t, "cluster", r.cluster)
	nodeWin := r.window(t, "host", r.hosts["pve2"])
	otherWin := r.window(t, "host", r.hosts["pve1"])

	guest := alerts.Subject{ClusterID: r.cluster, Scope: alerts.ScopeTuple, CheckKey: alerts.MergedCheckKey, Item: "qemu/100", Metric: "pve.status"}
	ids := windowIDs(t, st, r.org, guest.MuteTarget(), r.now)
	if !ids[clusterWin] || !ids[nodeWin] || ids[otherWin] || len(ids) != 2 {
		t.Fatalf("guest windows = %v, want the cluster's %s and its node's %s", ids, clusterWin, nodeWin)
	}
	quorum := alerts.Subject{ClusterID: r.cluster, Scope: alerts.ScopeTuple, CheckKey: alerts.MergedCheckKey, Item: "cluster", Metric: "pve.quorate"}
	if ids := windowIDs(t, st, r.org, quorum.MuteTarget(), r.now); !ids[clusterWin] || len(ids) != 1 {
		t.Fatalf("quorum windows = %v, want only the cluster's", ids)
	}
	// A cluster window covers its nodes' own alerts too.
	if ids := windowIDs(t, st, r.org, alerts.HostTarget(r.hosts["pve3"]), r.now); !ids[clusterWin] || len(ids) != 1 {
		t.Fatalf("node windows = %v, want the cluster's", ids)
	}
}

func TestListFiltersByClusterAndMutesHostlessAlerts(t *testing.T) {
	r := newClusterRig(t)
	r.apply(t, "pve1", r.state(t, "pve1", "cluster", "pve.quorate", rules.StateCrit, 0))
	r.apply(t, "pve1", r.state(t, "pve1", "member/pve2", "pve.online", rules.StateCrit, 0))
	other := seedCluster(t, r.d, r.org, "elsewhere")
	r.exec(t, `INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, 'tuple', 'proxmox', 'cluster', 'pve.quorate', now(), 'crit', 'crit', now())`, r.org, other)
	ctx := db.WithOrgScope(context.Background(), r.org)

	views, _, err := r.svc.List(ctx, r.org, alerts.Filter{ClusterID: &r.cluster}, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 {
		t.Fatalf("cluster filter = %d alerts, want the quorum and the member alert", len(views))
	}
	for _, v := range views {
		if v.ClusterName != "lab" {
			t.Fatalf("view %+v lacks its cluster name", v)
		}
	}

	r.window(t, "cluster", r.cluster)
	muted := true
	page, total, err := r.svc.ListPage(ctx, r.org, alerts.Filter{Muted: &muted}, paging.Page{Number: 1, Size: 25, Sort: alerts.SortOpened, Desc: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(page) != 2 {
		t.Fatalf("muted = %d (%d rows), want lab's two alerts, not elsewhere's", total, len(page))
	}
	for _, v := range page {
		if v.ClusterName != "lab" || !v.Suppression.Muted {
			t.Fatalf("muted row %+v", v)
		}
	}
}

// TestWindowsForStaysInItsOrganization (fix round 1, M2): a guest target
// naming another organization's cluster and guest resolves no node and
// so none of that organization's windows.
func TestWindowsForStaysInItsOrganization(t *testing.T) {
	r := newClusterRig(t)
	st := alerts.NewSQLStore(r.d)
	r.exec(t, `INSERT INTO virt_guests (cluster_id, guest_id, org_id, node_host_id, type, name, status, should_run, reported_at)
		VALUES ($1, '100', $2, $3, 'qemu', 'web', 'running', true, now())`, r.cluster, r.org, r.hosts["pve2"])
	r.window(t, "host", r.hosts["pve2"])
	r.window(t, "cluster", r.cluster)
	other, _ := seedHost(t, r.d)
	guest := alerts.Subject{ClusterID: r.cluster, Scope: alerts.ScopeTuple, CheckKey: alerts.MergedCheckKey, Item: "qemu/100", Metric: "pve.status"}
	if ids := windowIDs(t, st, other, guest.MuteTarget(), r.now); len(ids) != 0 {
		t.Fatalf("another organization's lookup found windows %v", ids)
	}
}

// TestWindowsForStandaloneClusterAlertIncludeItsNode (fix round 1, M5): a
// standalone node's cluster alert is also muted by the node's own window.
func TestWindowsForStandaloneClusterAlertIncludeItsNode(t *testing.T) {
	r := newClusterRig(t)
	st := alerts.NewSQLStore(r.d)
	r.exec(t, `DELETE FROM virt_nodes WHERE host_id <> $1`, r.hosts["pve1"])
	nodeWin := r.window(t, "host", r.hosts["pve1"])
	sub := alerts.Subject{ClusterID: r.cluster, Scope: alerts.ScopeTuple, CheckKey: alerts.MergedCheckKey, Item: "storage/nfs", Metric: "pve.used_pct"}
	if ids := windowIDs(t, st, r.org, sub.MuteTarget(), r.now); ids[nodeWin] {
		t.Fatalf("a clustered node's window muted its cluster's alert: %v", ids)
	}
	r.exec(t, `UPDATE virt_clusters SET standalone = true WHERE id = $1`, r.cluster)
	if ids := windowIDs(t, st, r.org, sub.MuteTarget(), r.now); !ids[nodeWin] {
		t.Fatalf("windows = %v, want the standalone node's %s", ids, nodeWin)
	}
}

// countingStore counts the window lookups a Service makes.
type countingStore struct {
	*alerts.SQLStore
	lookups int
}

func (c *countingStore) WindowsFor(ctx context.Context, org uuid.UUID, t alerts.MuteTarget, now time.Time) ([]maintenance.Occurrence, error) {
	c.lookups++
	return c.SQLStore.WindowsFor(ctx, org, t, now)
}

// TestMutedFilterLooksUpWindowsOncePerNode (fix round 1, M7): the muted
// filter over many guest alerts on one node asks for that node's windows
// once, not once per guest, and the rows' labels reuse the answer.
func TestMutedFilterLooksUpWindowsOncePerNode(t *testing.T) {
	r := newClusterRig(t)
	for i := 100; i < 110; i++ {
		id := strconv.Itoa(i)
		r.exec(t, `INSERT INTO virt_guests (cluster_id, guest_id, org_id, node_host_id, type, name, status, should_run, reported_at)
			VALUES ($1, $2, $3, $4, 'qemu', $2, 'running', true, now())`, r.cluster, id, r.org, r.hosts["pve2"])
		r.exec(t, `INSERT INTO alerts (org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at)
			VALUES ($1, $2, 'tuple', 'proxmox', $3, 'pve.backup_age_seconds', now(), 'warn', 'warn', now())`, r.org, r.cluster, "qemu/"+id)
	}
	r.window(t, "host", r.hosts["pve2"])
	st := &countingStore{SQLStore: alerts.NewSQLStore(r.d)}
	svc := alerts.NewService(st, func() time.Time { return r.now })
	muted := true
	page, total, err := svc.ListPage(db.WithOrgScope(context.Background(), r.org), r.org, alerts.Filter{Muted: &muted},
		paging.Page{Number: 1, Size: 25, Sort: alerts.SortOpened, Desc: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 10 || len(page) != 10 {
		t.Fatalf("muted = %d (%d rows), want the ten guests on pve2", total, len(page))
	}
	if st.lookups != 1 {
		t.Fatalf("window lookups = %d, want 1", st.lookups)
	}
}
