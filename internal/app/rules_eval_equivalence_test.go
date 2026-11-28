package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// park takes every host of f out of the claim — clean, and due an hour
// from now in name order (seedEvalFleet's order) — so a tick evaluates
// only the organizations a test marks due.
func (f evalFleet) park(t *testing.T, d *db.DB) {
	t.Helper()
	if _, err := d.Pool().Exec(context.Background(), `
		UPDATE check_eval_cursor c SET dirty_at = 'epoch', retry_after = NULL,
			next_due_at = now() + interval '1 hour' + o.rank * interval '1 second'
		FROM (SELECT id, row_number() OVER (ORDER BY name) AS rank FROM hosts WHERE org_id = $1) o
		WHERE c.host_id = o.id`, f.org); err != nil {
		t.Fatal(err)
	}
}

// drift is the second round's change, applied to a fleet: one host's cpu
// drops (its warn resolves), one host's disk fills, one host's tag moves
// it into another monitoring group (a resolve input write), and the
// cluster regains its quorum (the merged alert closes) while pve3 stays
// offline.
func (f evalFleet) drift(t *testing.T, d *db.DB, now time.Time) {
	t.Helper()
	ctx := context.Background()
	q := gen.New(d.Pool())
	report := func(host, key, item, metric string, v float64) {
		t.Helper()
		if err := q.UpsertCheckCurrent(ctx, gen.UpsertCheckCurrentParams{
			OrgID: f.org, HostID: f.hosts[host], CheckKey: key, Item: item, Metric: metric, Value: &v, At: now.Add(-10 * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	report("host-005", "cpu", "", "cpu.used_pct", 5)
	report("host-001", "disk", "/", "disk.used_pct", 99)
	for _, node := range []string{"pve1", "pve2", "pve3"} {
		report(node, "proxmox", "cluster", "pve.quorate", 1)
		report(node, "proxmox", "member/pve3", "pve.online", 0)
	}
	if _, err := d.Pool().Exec(ctx, `UPDATE host_tags SET value = 'r0' WHERE host_id = $1 AND key = 'role'`, f.hosts["host-002"]); err != nil {
		t.Fatal(err)
	}
}

// evalOutcome is everything one fleet's evaluation wrote, by host, rule
// and cluster name rather than by id, one line per row, sorted: check
// states, state changes, roll-ups, next due times, alerts with their
// events.
func evalOutcome(t *testing.T, d *db.DB, f evalFleet) []string {
	t.Helper()
	queries := map[string]string{
		"state": `
			SELECT h.name || ' ' || (to_jsonb(s) - 'org_id' - 'host_id' - 'rule_id')::text || ' ' || COALESCE(r.name, '')
			FROM check_states s JOIN hosts h ON h.id = s.host_id LEFT JOIN check_rules r ON r.id = s.rule_id
			WHERE s.org_id = $1`,
		"change": `
			SELECT h.name || ' ' || (to_jsonb(c) - 'org_id' - 'host_id' - 'rule_id' - 'id')::text || ' ' || COALESCE(r.name, '')
			FROM check_state_changes c JOIN hosts h ON h.id = c.host_id LEFT JOIN check_rules r ON r.id = c.rule_id
			WHERE c.org_id = $1`,
		"rollup": `
			SELECT h.name || ' ' || (to_jsonb(s) - 'org_id' - 'host_id')::text
			FROM check_host_states s JOIN hosts h ON h.id = s.host_id WHERE s.org_id = $1`,
		"due": `
			SELECT h.name || ' ' || c.next_due_at::text
			FROM check_eval_cursor c JOIN hosts h ON h.id = c.host_id WHERE c.org_id = $1`,
		"alert": `
			SELECT COALESCE(h.name, '') || ' ' || COALESCE(v.name, '') || ' '
				|| (to_jsonb(a) - 'id' - 'org_id' - 'host_id' - 'cluster_id')::text || ' '
				|| COALESCE((SELECT string_agg(e.kind || '@' || e.at::text, ',' ORDER BY e.at, e.kind)
					FROM alert_events e WHERE e.alert_id = a.id), '')
			FROM alerts a LEFT JOIN hosts h ON h.id = a.host_id LEFT JOIN virt_clusters v ON v.id = a.cluster_id
			WHERE a.org_id = $1`,
	}
	var out []string
	for kind, sql := range queries {
		rows, err := d.Pool().Query(context.Background(), sql, f.org)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			out = append(out, kind+" "+line)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(out)
	return out
}

// TestBatchedEvaluationMatchesPerHostEvaluation (backlog 3.32): the same
// fleets evaluated the way they were before 3.32 — the uncached
// ResolveHostWithLocal and GroupsForHost per host (legacyHostChecks) and
// a batch of one, so every host also reads its organization's rules
// itself — and the way Build wires them now — ResolveForEvaluation over
// the resolve cache and the default batch, two organizations whose rules
// differ sharing each tick — write the same states, changes, roll-ups,
// next due times and alerts, the cluster pass's merged alerts included,
// over two rounds with a resolve input written in between.
func TestBatchedEvaluationMatchesPerHostEvaluation(t *testing.T) {
	d := testdb.Open(t)
	now := time.Now().UTC().Truncate(time.Second)
	clock := func() time.Time { return now }
	big := fleetSpec{hosts: 12, groups: 5, cpuCrit: 80}
	small := fleetSpec{hosts: 6, groups: 2, cpuCrit: 30}
	spec := func(s fleetSpec, slug string) fleetSpec { s.slug = slug; return s }
	perHost := []evalFleet{seedEvalFleet(t, d, spec(big, "per-host-a"), now), seedEvalFleet(t, d, spec(small, "per-host-c"), now)}
	batched := []evalFleet{seedEvalFleet(t, d, spec(big, "batched-a"), now), seedEvalFleet(t, d, spec(small, "batched-c"), now)}
	all := append(append([]evalFleet{}, perHost...), batched...)
	oldTicker := evalTicker(d, perHostPath, 1, clock)
	newTicker := evalTicker(d, batchedPath, 200, clock)

	// run evaluates fleets — every other fleet parked — and returns what
	// each wrote, read before anything else touches their cursors.
	run := func(fleets []evalFleet, batchedRun bool) [][]string {
		t.Helper()
		for _, f := range all {
			f.park(t, d)
		}
		want := 0
		for _, f := range fleets {
			f.markDue(t, d)
			want += len(f.hosts)
		}
		got := 0
		if batchedRun {
			n, err := newTicker.Tick(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got = n
		} else {
			for range want + 1 {
				n, err := oldTicker.Tick(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if n == 0 {
					break
				}
				got += n
			}
		}
		if got != want {
			t.Fatalf("batched=%v evaluated %d hosts, want %d in one pass", batchedRun, got, want)
		}
		out := make([][]string, len(fleets))
		for i, f := range fleets {
			out[i] = evalOutcome(t, d, f)
		}
		return out
	}
	compare := func(round string, musts ...string) {
		t.Helper()
		want, got := run(perHost, false), run(batched, true)
		var alerts []string
		for i := range want {
			if strings.Join(want[i], "\n") != strings.Join(got[i], "\n") {
				t.Fatalf("%s, fleet %d: batched evaluation differs from per-host evaluation\nper host:\n%s\nbatched:\n%s",
					round, i, strings.Join(want[i], "\n"), strings.Join(got[i], "\n"))
			}
			for _, line := range got[i] {
				if strings.HasPrefix(line, "alert ") {
					alerts = append(alerts, line)
				}
			}
		}
		// The fixture must exercise what it claims to.
		joined := strings.Join(alerts, "\n")
		for _, must := range musts {
			if !strings.Contains(joined, must) {
				t.Fatalf("%s: no alert with %s; the fixture no longer covers it", round, must)
			}
		}
	}

	compare("first round", `"metric": "pve.quorate"`, `"item": "member/pve3"`, `"metric": "cpu.used_pct"`, `"check_key": "disk-r0"`)
	// Inside the cache's age limit (its clock is this one): only the
	// resolve generation can make the batched side see the tag move.
	now = now.Add(checks.DefaultResolveCacheMaxAge / 2)
	for _, f := range all {
		f.drift(t, d, now)
	}
	compare("second round", `"closed_reason": "resolved"`)
}
