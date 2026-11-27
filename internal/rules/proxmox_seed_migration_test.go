package rules_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// proxmoxRuleNames are the eleven seed rules migration 00141 backfills.
var proxmoxRuleNames = []string{
	"Proxmox cluster not quorate", "Proxmox node offline", "Proxmox storage not active",
	"Proxmox storage usage warning", "Proxmox storage usage critical", "Proxmox guest not running",
	"Proxmox backup too old", "Proxmox HA error", "Ceph health warning", "Ceph health error",
	"Proxmox replication failed",
}

// TestProxmoxRulesMigrationMatchesSeedForOrg (backlog 3.133a): migration
// 00141 writes the eleven Proxmox VE seed rules for an organization that
// existed before it, SeedForOrg writes them for one created afterwards,
// and the two agree on every column but the ids, organization and
// timestamps. An organization already holding a rule of one of the names
// keeps it and gets no second one; the Down removes only the seed rows
// and Up puts them back.
func TestProxmoxRulesMigrationMatchesSeedForOrg(t *testing.T) {
	d, err := db.Open(ctx, testdb.FreshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.MigrateTo(ctx, 140); err != nil {
		t.Fatal(err)
	}
	plain, taken := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO organizations (id, slug, name) VALUES ($1, 'plain', 'plain'), ($2, 'taken', 'taken')`, plain, taken); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO check_rules (id, org_id, name, origin, scope, check_key, metric, severity, mode, ast, source)
		VALUES (gen_random_uuid(), $1, 'Proxmox backup too old', 'user', 'org', 'cpu', 'cpu.used_pct', 'crit', 'expression',
		'{"kind":"compare","op":">","args":[{"kind":"metric","name":"cpu.used_pct"},{"kind":"number","num":50}]}', 'cpu.used_pct > 50')`, taken); err != nil {
		t.Fatal(err)
	}
	operatorRow := func() string { return namedRuleRows(ctx, t, d, taken, proxmoxRuleNames)["Proxmox backup too old"] }
	before := operatorRow()

	if err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	created := seedOrg(t, d, "created")
	if err := rules.NewService(rules.NewSQLStore(d)).SeedForOrg(db.WithOrgScope(ctx, created), created); err != nil {
		t.Fatal(err)
	}
	fromSeed := namedRuleRows(ctx, t, d, created, proxmoxRuleNames)
	if len(fromSeed) != len(proxmoxRuleNames) {
		t.Fatalf("SeedForOrg wrote %d of the rules, want %d", len(fromSeed), len(proxmoxRuleNames))
	}
	assertAfterUp := func(t *testing.T) {
		t.Helper()
		fromMigration := namedRuleRows(ctx, t, d, plain, proxmoxRuleNames)
		for _, name := range proxmoxRuleNames {
			if fromMigration[name] != fromSeed[name] {
				t.Errorf("%s from migration 00141 = %s\nwant SeedForOrg's %s", name, fromMigration[name], fromSeed[name])
			}
		}
		gotTaken := namedRuleRows(ctx, t, d, taken, proxmoxRuleNames)
		if len(gotTaken) != len(proxmoxRuleNames) || gotTaken["Proxmox backup too old"] != before {
			t.Errorf("taken = %d rules, its backup rule %s; want all names once and the operator's own %s",
				len(gotTaken), gotTaken["Proxmox backup too old"], before)
		}
	}
	assertAfterUp(t)

	sqlDB := stdlib.OpenDBFromPool(d.Pool())
	defer sqlDB.Close() //nolint:errcheck
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS(filepath.Join("..", "db", "migrations")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 140); err != nil {
		t.Fatalf("roll back 00141: %v", err)
	}
	var seeds int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM check_rules WHERE name = ANY($1) AND origin = 'seed'`, proxmoxRuleNames).Scan(&seeds); err != nil {
		t.Fatal(err)
	}
	if seeds != 0 || operatorRow() != before {
		t.Fatalf("after Down: %d seed rows and the operator's row %q; want none and %q", seeds, operatorRow(), before)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("re-apply 00141: %v", err)
	}
	assertAfterUp(t)
}
