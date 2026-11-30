package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestPersonalNotifyMigrationLeavesHistoryUnrecorded: alert events written
// before 00156 carry no recorded_at, so the personal pass never reads them,
// and every later event is stamped when it is written (backlog 4.44a, R8).
func TestPersonalNotifyMigrationLeavesHistoryUnrecorded(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, testdb.FreshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.MigrateTo(ctx, 155); err != nil {
		t.Fatal(err)
	}
	org := seedOrg(t, d)
	host := seedHost(t, d, org)
	alert, event := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, $3, 'tuple', 'cpu', 'usage', now(), 'crit', 'crit', now())`, alert, org, host); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO alert_events (id, org_id, alert_id, at, kind) VALUES ($1, $2, $3, now(), 'opened')`, event, org, alert); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	var old, fresh bool
	if err := d.Pool().QueryRow(ctx, `SELECT recorded_at IS NULL FROM alert_events WHERE id = $1`, event).Scan(&old); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO alert_events (org_id, alert_id, at, kind) VALUES ($1, $2, now() - interval '3 hours', 'closed')`, org, alert); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool().QueryRow(ctx, `SELECT recorded_at > now() - interval '1 minute' FROM alert_events WHERE kind = 'closed'`).Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	if !old || !fresh {
		t.Fatalf("recorded_at: old event null = %v, new event recorded now = %v", old, fresh)
	}
}
