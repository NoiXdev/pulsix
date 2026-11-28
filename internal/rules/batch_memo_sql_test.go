package rules_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/rules"
)

// listRulesCounter is a pgx tracer counting ListRules statements.
type listRulesCounter struct{ n atomic.Int64 }

func (c *listRulesCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(strings.TrimSpace(data.SQL), "-- name: ListRules ") {
		c.n.Add(1)
	}
	return ctx
}

func (c *listRulesCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestBatchReadsEachOrganizationsRulesOnce (backlog 3.32): one batch over
// hosts of two organizations, interleaved in the claim, reads each
// organization's rules once, judges each host by its own organization's
// rules only, and the next batch reads them afresh — a rule edited
// between two ticks judges the second.
func TestBatchReadsEachOrganizationsRulesOnce(t *testing.T) {
	counter := &listRulesCounter{}
	d := testdb.OpenTraced(t, counter)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	cpu := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}

	orgRule := func(org uuid.UUID, threshold float64) rules.Rule {
		r := hostRule(org, uuid.Nil)
		r.Scope, r.HostID, r.For, r.Severity = rules.ScopeOrg, nil, 0, rules.SeverityCrit
		r.Trigger = compare(">", metric("cpu.used_pct"), number(threshold))
		return r
	}
	orgA, orgB := seedOrg(t, d, "memo-a"), seedOrg(t, d, "memo-b")
	ruleA, ruleB := orgRule(orgA, 50), orgRule(orgB, 90)
	store := rules.NewSQLStore(d)
	for _, r := range []rules.Rule{ruleA, ruleB} {
		if err := store.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	org := map[uuid.UUID]uuid.UUID{}
	var all []uuid.UUID
	for i := range 3 {
		for _, o := range []uuid.UUID{orgA, orgB} {
			h := seedHost(t, d, o, "h"+string(rune('0'+i)))
			insertCurrent(t, d, o, h, cpu, ptr(70.0), nil, now.Add(-10*time.Second), "")
			org[h] = o
			all = append(all, h)
		}
	}
	tick := func() map[uuid.UUID]rules.State {
		t.Helper()
		for _, h := range all {
			markDirty(t, d, org[h], h)
		}
		counter.n.Store(0)
		tk := rules.NewTicker(rules.NewEvalSQLStore(d, cpuMinute(), items.NewSQLStore(d), testAgentWindow, discard()), &fakeSink{},
			rules.WithTickerClock(func() time.Time { return now }), rules.WithTickerLogger(discard()))
		if n, err := tk.Tick(ctx); err != nil || n != len(all) {
			t.Fatalf("tick evaluated %d hosts (%v), want %d", n, err, len(all))
		}
		out := map[uuid.UUID]rules.State{}
		for _, h := range all {
			states, err := store.StatesForHost(ctx, org[h], h)
			if err != nil || len(states) != 1 {
				t.Fatalf("states of %s: %+v, %v", h, states, err)
			}
			out[h] = states[0].State
		}
		return out
	}

	got := tick()
	if n := counter.n.Load(); n != 2 {
		t.Fatalf("ListRules ran %d times for a batch over two organizations, want 2", n)
	}
	for h, st := range got {
		want := rules.StateOK
		if org[h] == orgA {
			want = rules.StateCrit
		}
		if st != want {
			t.Fatalf("host of %s judged %s, want %s by its own organization's rule", org[h], st, want)
		}
	}

	ruleB.Trigger = compare(">", metric("cpu.used_pct"), number(60))
	if err := store.Update(ctx, ruleB); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	for h, st := range tick() {
		if st != rules.StateCrit {
			t.Fatalf("after B's rule was edited, host of %s judged %s, want crit", org[h], st)
		}
	}
	if n := counter.n.Load(); n != 2 {
		t.Fatalf("ListRules ran %d times in the second batch, want 2", n)
	}
}
