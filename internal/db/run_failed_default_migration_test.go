package db_test

import (
	"context"
	"testing"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestRunFailedDefaultMigration: 00169 turns the installation's in-app "run
// failed" cell on where seeding wrote it off and nobody changed it since
// (backlog 2.157, plan R8); an administrator's later change stays, and push
// stays off.
func TestRunFailedDefaultMigration(t *testing.T) {
	for _, tc := range []struct {
		name        string
		changeAfter string
		want        bool
	}{
		{"seeded", "1 second", true},
		{"changed by an administrator", "1 day", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			d, err := db.Open(ctx, testdb.FreshDatabase(t))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if err := d.MigrateTo(ctx, 168); err != nil {
				t.Fatal(err)
			}
			for _, r := range []struct {
				event, kind string
				enabled     bool
				at          string
			}{
				{"alert_critical", "in_app", true, "interval '0'"},
				{"run_failed", "in_app", false, "interval '" + tc.changeAfter + "'"},
				{"run_failed", "push", false, "interval '0'"},
			} {
				if _, err := d.Pool().Exec(ctx, `INSERT INTO personal_notify_prefs (layer, event, kind, enabled, updated_at)
					VALUES ('installation', $1, $2, $3, timestamptz '2026-01-01 00:00:00+00' + `+r.at+`)`, r.event, r.kind, r.enabled); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			for kind, want := range map[string]bool{"in_app": tc.want, "push": false} {
				var got bool
				if err := d.Pool().QueryRow(ctx, `SELECT enabled FROM personal_notify_prefs WHERE layer = 'installation' AND event = 'run_failed' AND kind = $1`, kind).Scan(&got); err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Errorf("run_failed/%s = %v, want %v", kind, got, want)
				}
			}
		})
	}
}
