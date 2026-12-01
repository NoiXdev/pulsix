package alerts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// capture remembers the SQL and arguments of the one named statement.
type capture struct {
	mu   sync.Mutex
	name string
	sql  string
	args []any
}

func (c *capture) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "-- name: "+c.name+" ") {
		c.mu.Lock()
		c.sql, c.args = data.SQL, data.Args
		c.mu.Unlock()
	}
	return ctx
}

func (c *capture) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// planFaults lists the plan nodes that make the batched window lookup
// quadratic: a join whose condition is an OR, and a correlated subplan
// evaluated per row (a hashed subplan, run once, is fine).
func planFaults(node any, out *[]string) {
	switch n := node.(type) {
	case map[string]any:
		for _, key := range []string{"Join Filter", "Filter", "Hash Cond", "Merge Cond"} {
			cond, _ := n[key].(string)
			// A scan's own Filter may OR (the time window, row-level
			// security); a join's condition may not.
			if key != "Filter" && strings.Contains(cond, " OR ") {
				*out = append(*out, fmt.Sprintf("%s with OR: %s", key, cond))
			}
			if strings.Contains(cond, "SubPlan") && !strings.Contains(cond, "hashed SubPlan") {
				*out = append(*out, fmt.Sprintf("%s runs a correlated subplan: %s", key, cond))
			}
		}
		if n["Parent Relationship"] == "SubPlan" && strings.HasPrefix(fmt.Sprint(n["Subplan Name"]), "SubPlan") {
			*out = append(*out, fmt.Sprintf("correlated %v", n["Subplan Name"]))
		}
		for _, v := range n {
			planFaults(v, out)
		}
	case []any:
		for _, v := range n {
			planFaults(v, out)
		}
	}
}

// TestWindowsForHostsPlanHasNoCorrelatedJoin (status pages 5A-2, fix
// round 1, finding 1): over 1 000 servers in nested inventory groups,
// with group, host and cluster windows, the batched lookup is planned
// without an OR'd join or a correlated subplan, so its cost grows with
// windows + hosts + ancestors, not with their product.
func TestWindowsForHostsPlanHasNoCorrelatedJoin(t *testing.T) {
	c := &capture{name: "ListMaintenanceWindowsForHosts"}
	d := testdb.OpenTraced(t, c)
	ctx := context.Background()
	org, first := seedHost(t, d)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%.60s: %v", sql, err)
		}
	}
	exec(`INSERT INTO hosts (id, org_id, zone_id, name, address)
		SELECT gen_random_uuid(), $1, h.zone_id, 'srv-' || i, '10.0.0.1' FROM hosts h, generate_series(1, 999) i WHERE h.id = $2`, org, first)
	// 50 sites with 4 racks each; every host sits in one rack.
	exec(`INSERT INTO inventory_groups (id, org_id, name) SELECT gen_random_uuid(), $1, 'site-' || i FROM generate_series(1, 50) i`, org)
	exec(`INSERT INTO inventory_groups (id, org_id, name, parent_id)
		SELECT gen_random_uuid(), $1, 'rack-' || s.name || '-' || i, s.id FROM inventory_groups s, generate_series(1, 4) i WHERE s.org_id = $1 AND s.parent_id IS NULL`, org)
	exec(`INSERT INTO inventory_memberships (group_id, host_id, org_id)
		SELECT r.id, h.id, $1 FROM (SELECT id, row_number() OVER (ORDER BY id) - 1 AS n FROM hosts WHERE org_id = $1) h
		JOIN (SELECT id, row_number() OVER (ORDER BY id) - 1 AS n FROM inventory_groups WHERE org_id = $1 AND parent_id IS NOT NULL) r ON r.n = h.n % 200`, org)
	now := time.Now().UTC()
	exec(`INSERT INTO maintenance_windows (id, org_id, name, target_kind, group_id, starts_at, ends_at)
		SELECT gen_random_uuid(), $1, 'w-' || id, 'inventory_group', id, $2, $3 FROM inventory_groups WHERE org_id = $1 AND parent_id IS NULL LIMIT 5`,
		org, now.Add(-time.Hour), now.Add(time.Hour))
	exec(`INSERT INTO maintenance_windows (id, org_id, name, target_kind, host_id, starts_at, ends_at)
		SELECT gen_random_uuid(), $1, 'h-' || id, 'host', id, $2, $3 FROM hosts WHERE org_id = $1 LIMIT 20`,
		org, now.Add(-time.Hour), now.Add(time.Hour))
	exec(`ANALYZE hosts, inventory_groups, inventory_memberships, maintenance_windows`)

	var hosts []uuid.UUID
	rows, err := d.Pool().Query(ctx, `SELECT id FROM hosts WHERE org_id = $1`, org)
	if err != nil {
		t.Fatal(err)
	}
	if hosts, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		t.Fatal(err)
	}
	got, err := alerts.NewSQLStore(d).WindowsForHosts(ctx, org, hosts, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 100 {
		t.Fatalf("fixture: %d hosts covered", len(got))
	}
	c.mu.Lock()
	sql, args := c.sql, c.args
	c.mu.Unlock()
	if sql == "" {
		t.Fatal("the batched lookup was not seen")
	}
	var raw []byte
	if err := d.Pool().QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+sql, args...).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var doc []map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("plan %s: %v", raw, err)
	}
	var faults []string
	planFaults(doc[0]["Plan"], &faults)
	if len(faults) > 0 {
		t.Fatalf("the batched window lookup is planned per (window, host) pair:\n%s\n%s", strings.Join(faults, "\n"), raw)
	}
	t.Logf("1 000 hosts, %d covered: %.1f ms", len(got), doc[0]["Execution Time"])
}
