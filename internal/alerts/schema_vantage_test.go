package alerts_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

func insertVantageAlert(d *db.DB, org, host uuid.UUID, scope, vantage string) error {
	_, err := d.Pool().Exec(context.Background(), `
		INSERT INTO alerts (org_id, host_id, scope, check_key, metric, vantage,
			opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, $3, CASE WHEN $3 = 'host' THEN '' ELSE 'http' END,
			CASE WHEN $3 = 'host' THEN '' ELSE 'http.response_ms' END, $4,
			now(), 'warn', 'warn', now())`,
		org, host, scope, vantage)
	return err
}

func insertVantageState(d *db.DB, org, host uuid.UUID, vantage string) error {
	_, err := d.Pool().Exec(context.Background(), `
		INSERT INTO check_states (org_id, host_id, check_key, metric, vantage, state, since, evaluated_at)
		VALUES ($1, $2, 'http', 'http.response_ms', $3, 'ok', now(), now())`,
		org, host, vantage)
	return err
}

// TestVantageSchema pins migration 00148 (backlog 3.77): a tuple's state
// and its open alert are kept per vantage point — the empty vantage (the combined result),
// 'manager' or a canonical host id, nothing else — a host-scope alert has
// none, and a rule names a vantage only when it judges per vantage.
func TestVantageSchema(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d)
	agent := uuid.Must(uuid.NewV7()).String()

	for _, v := range []string{"", "manager", agent} {
		if err := insertVantageState(d, org, host, v); err != nil {
			t.Fatalf("state of vantage %q: %v", v, err)
		}
		if err := insertVantageAlert(d, org, host, "tuple", v); err != nil {
			t.Fatalf("open alert of vantage %q: %v", v, err)
		}
	}
	if err := insertVantageState(d, org, host, "manager"); err == nil {
		t.Error("a second state of the same tuple and vantage was accepted")
	}
	if err := insertVantageAlert(d, org, host, "tuple", agent); err == nil {
		t.Error("a second open alert of the same subject and vantage was accepted")
	}
	for _, bad := range []string{"Manager", "not-a-uuid", "  "} {
		if err := insertVantageState(d, org, host, bad); err == nil {
			t.Errorf("state vantage %q was accepted", bad)
		}
		if err := insertVantageAlert(d, org, host, "tuple", bad); err == nil {
			t.Errorf("alert vantage %q was accepted", bad)
		}
	}
	if err := insertVantageAlert(d, org, host, "host", "manager"); err == nil {
		t.Error("a host-scope alert with a vantage was accepted")
	}

	ctx := context.Background()
	rule := func(perVantage bool, vantage *string) error {
		_, err := d.Pool().Exec(ctx, `
			INSERT INTO check_rules (id, org_id, name, scope, check_key, metric, severity, mode, ast, source, per_vantage, vantage)
			VALUES ($1, $2, 'slow', 'org', 'http', 'http.response_ms', 'warn', 'form', '{}', 'x', $3, $4)`,
			uuid.Must(uuid.NewV7()), org, perVantage, vantage)
		return err
	}
	manager, junk := "manager", "frankfurt"
	if err := rule(false, nil); err != nil {
		t.Fatalf("a combined rule: %v", err)
	}
	if err := rule(true, nil); err != nil {
		t.Fatalf("a per-vantage rule for every vantage: %v", err)
	}
	if err := rule(true, &manager); err != nil {
		t.Fatalf("a per-vantage rule for the manager: %v", err)
	}
	if err := rule(false, &manager); err == nil {
		t.Error("a vantage on a combined rule was accepted")
	}
	if err := rule(true, &junk); err == nil {
		t.Error("a malformed rule vantage was accepted")
	}
	var perVantage bool
	if err := d.Pool().QueryRow(ctx, `SELECT column_default = 'false' FROM information_schema.columns
		WHERE table_name = 'check_rules' AND column_name = 'per_vantage'`).Scan(&perVantage); err != nil || !perVantage {
		t.Errorf("check_rules.per_vantage default false: %v %v", perVantage, err)
	}
}

// TestVantageChecksAreNotValidated (fix round 1, finding 4): the CHECKs on
// the two unbounded tables are added NOT VALID, so the migration does not
// scan them; TestVantageSchema shows they still hold for new rows.
func TestVantageChecksAreNotValidated(t *testing.T) {
	d := testdb.Open(t)
	for name, wantValid := range map[string]bool{
		"check_states_vantage_check": false, "alerts_vantage_check": false, "check_rules_vantage_check": true,
	} {
		var valid bool
		if err := d.Pool().QueryRow(context.Background(), `SELECT convalidated FROM pg_constraint WHERE conname = $1`, name).Scan(&valid); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if valid != wantValid {
			t.Errorf("%s validated = %v, want %v", name, valid, wantValid)
		}
	}
}
