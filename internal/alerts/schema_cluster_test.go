package alerts_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// seedCluster adds a virtualization cluster to org (migration 00140), the
// subject a cluster alert names (migration 00141).
func seedCluster(t *testing.T, d *db.DB, org uuid.UUID, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(context.Background(),
		`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', $3, $4)`,
		id, org, "sha256:"+id.String(), name); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertSubjectRow(d *db.DB, org uuid.UUID, host, cluster *uuid.UUID, scope, item string, closed bool) error {
	_, err := d.Pool().Exec(context.Background(), `
		INSERT INTO alerts (org_id, host_id, cluster_id, scope, check_key, item, metric,
			opened_at, severity, peak_severity, severity_changed_at, closed_at, closed_reason)
		VALUES ($1, $2, $3, $4, CASE WHEN $4 = 'host' THEN '' ELSE 'proxmox' END, $5,
			CASE WHEN $4 = 'host' THEN '' ELSE 'pve.quorate' END,
			now(), 'crit', 'crit', now(),
			CASE WHEN $6 THEN now() END, CASE WHEN $6 THEN 'resolved' END)`,
		org, host, cluster, scope, item, closed)
	return err
}

// TestClusterAlertSchema pins migration 00141's subject rules: an alert
// names a host, a cluster or both; one without a host is a tuple alert;
// one open alert per cluster subject, any number closed; and a deleted
// cluster takes its alerts with it, as a deleted host does.
func TestClusterAlertSchema(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d)
	cluster := seedCluster(t, d, org, "lab")
	ctx := context.Background()

	if err := insertSubjectRow(d, org, nil, &cluster, "tuple", "cluster", false); err != nil {
		t.Fatalf("a cluster alert without a host: %v", err)
	}
	if err := insertSubjectRow(d, org, nil, &cluster, "tuple", "cluster", false); err == nil {
		t.Fatal("a second open alert on the same cluster subject was accepted")
	}
	if err := insertSubjectRow(d, org, nil, &cluster, "tuple", "cluster", true); err != nil {
		t.Fatalf("a closed episode of the same cluster subject: %v", err)
	}
	if err := insertSubjectRow(d, org, &host, &cluster, "tuple", "member/pve2", false); err != nil {
		t.Fatalf("a member alert on a node's host with its cluster: %v", err)
	}
	if err := insertSubjectRow(d, org, nil, nil, "tuple", "cluster", false); err == nil {
		t.Fatal("an alert with neither a host nor a cluster was accepted")
	}
	if err := insertSubjectRow(d, org, nil, &cluster, "host", "", false); err == nil {
		t.Fatal("a host-scope alert without a host was accepted")
	}
	other := seedCluster(t, d, org, "other")
	if err := insertSubjectRow(d, org, nil, &other, "tuple", "cluster", false); err != nil {
		t.Fatalf("the same item on another cluster: %v", err)
	}

	if _, err := d.Pool().Exec(ctx, `DELETE FROM virt_clusters WHERE id = $1`, cluster); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM alerts WHERE org_id = $1`, org).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Fatalf("after deleting the cluster %d alerts are left, want only the other cluster's 1", left)
	}
}
