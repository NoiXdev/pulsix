package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestRunRequestNotifyMigrationMarksExpiredRequests: 00146 marks a request
// still stored pending but already expired as handled, so it never sits in
// the notifier's announce index; an open pending request and a decided one
// stay unmarked (review finding 10 of backlog 2.117).
func TestRunRequestNotifyMigrationMarksExpiredRequests(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, testdb.FreshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.MigrateTo(ctx, 144); err != nil {
		t.Fatal(err)
	}
	org := seedOrg(t, d)
	template := seedJobTemplate(t, d, org, "deploy")
	user := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1, 'rrn@example.test', 'R')`, user); err != nil {
		t.Fatal(err)
	}
	expired, open, rejected := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, r := range []struct {
		id      uuid.UUID
		status  string
		expires string
	}{{expired, "pending", "now() - interval '1 hour'"}, {open, "pending", "now() + interval '1 hour'"}, {rejected, "rejected", "now() - interval '1 hour'"}} {
		if _, err := d.Pool().Exec(ctx, `INSERT INTO run_requests (id, org_id, kind, template_id, template_revision, reason, requested_by_user, status, expires_at)
			VALUES ($1, $2, 'run', $3, 1, 'x', $4, $5, `+r.expires+`)`, r.id, org, template, user, r.status); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]bool{expired: true, open: false, rejected: false} {
		var waiting, closed bool
		if err := d.Pool().QueryRow(ctx, `SELECT notified_waiting_at IS NOT NULL, notified_closed_at IS NOT NULL FROM run_requests WHERE id = $1`, id).Scan(&waiting, &closed); err != nil {
			t.Fatal(err)
		}
		if waiting != want || closed != want {
			t.Errorf("%v: marked %v/%v, want %v", id, waiting, closed, want)
		}
	}
}
