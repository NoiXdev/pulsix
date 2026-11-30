package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestInstallationNotifyDefaultsAreReadableInEveryScope: bound to an
// organization, a session reads the installation defaults and its own
// organization's rows, never another organization's or a person's rows
// (which carry no organization either), and cannot write an installation
// row (migration 00170, backlog 4.44d).
func TestInstallationNotifyDefaultsAreReadableInEveryScope(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	org, other := seedOrg(t, d), seedOrg(t, d)
	user := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'p')`, user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	ins := `INSERT INTO personal_notify_prefs (layer, org_id, user_id, event, kind, enabled) VALUES ($1, $2, $3, $4, 'in_app', true)`
	for _, row := range [][]any{
		{"installation", nil, nil, "run_failed"},
		{"org", org, nil, "run_failed"},
		{"org", other, nil, "run_failed"},
		{"user", nil, user, "run_failed"},
	} {
		if _, err := d.Pool().Exec(ctx, ins, row...); err != nil {
			t.Fatal(err)
		}
	}
	var layers []string
	if err := d.WithOrg(ctx, org, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT layer || ':' || COALESCE(org_id::text, '') FROM personal_notify_prefs ORDER BY 1`)
		if err != nil {
			return err
		}
		layers, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"installation:", "org:" + org.String()}; len(layers) != 2 || layers[0] != want[0] || layers[1] != want[1] {
		t.Fatalf("visible under the organization's scope = %v, want %v", layers, want)
	}
	err := d.WithOrg(ctx, org, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE personal_notify_prefs SET enabled = false WHERE layer = 'installation'`)
		if err != nil {
			return err
		}
		var on bool
		if err := tx.QueryRow(ctx, `SELECT enabled FROM personal_notify_prefs WHERE layer = 'installation'`).Scan(&on); err != nil {
			return err
		}
		if !on {
			t.Fatal("a scoped session changed an installation default")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
