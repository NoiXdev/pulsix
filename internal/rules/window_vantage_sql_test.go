package rules_test

import (
	"context"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/rules"
)

// insertProbeSample writes one vantage point's history row (probe_samples,
// 3.13a): the probe store's own write, called directly.
func insertProbeSample(t *testing.T, d *db.DB, org, host uuid.UUID, tuple rules.Tuple, at time.Time, value *float64, label *string) {
	t.Helper()
	if err := gen.New(d.Pool()).InsertProbeSample(context.Background(), gen.InsertProbeSampleParams{
		At: at, OrgID: org, HostID: host, CheckKey: tuple.CheckKey, Vantage: tuple.Vantage, Item: tuple.Item,
		Metric: tuple.Metric, Value: value, Label: label,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestWindowsReadEachVantagesOwnSeries (backlog 3.140, R1, R4): a request
// naming a vantage aggregates that vantage's probe_samples alone — not the
// combined check_samples, not another vantage's, not another host's — with
// the combined evaluator's semantics: a gap only thins the window, a
// window holding no numeric sample is absent, rate over one sample is 0.
// A request without a vantage still reads the combined series.
func TestWindowsReadEachVantagesOwnSeries(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "vantage-windows")
	host := seedHost(t, d, org, "target")
	other := seedHost(t, d, org, "other")
	store := rules.NewEvalSQLStore(d, cpuMinute(), items.NewSQLStore(d), testAgentWindow, discard())
	now := time.Now().UTC().Truncate(time.Microsecond)

	agent, gapped := uuid.Must(uuid.NewV7()).String(), uuid.Must(uuid.NewV7()).String()
	combined := rules.Tuple{CheckKey: "web", Metric: "http.response_ms"}
	manager := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	fromAgent := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: agent}
	fromGapped := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: gapped}

	insertSample(t, d, org, host, combined, now.Add(-1*time.Minute), ptr(999.0), nil)
	insertProbeSample(t, d, org, host, manager, now.Add(-9*time.Minute), ptr(100.0), nil)
	insertProbeSample(t, d, org, host, manager, now.Add(-5*time.Minute), ptr(200.0), nil)
	insertProbeSample(t, d, org, host, manager, now.Add(-1*time.Minute), ptr(600.0), nil)
	// The agent missed the rounds between: a gap inside the window.
	insertProbeSample(t, d, org, host, fromAgent, now.Add(-9*time.Minute), ptr(50.0), nil)
	insertProbeSample(t, d, org, host, fromAgent, now.Add(-1*time.Minute), ptr(70.0), nil)
	// The gapped agent's last sample lies before every window asked for.
	insertProbeSample(t, d, org, host, fromGapped, now.Add(-20*time.Minute), ptr(5000.0), nil)
	// A discrete metric of the manager carries a label and no value.
	failure := rules.Tuple{CheckKey: "web", Metric: "http.failure", Vantage: "manager"}
	insertProbeSample(t, d, org, host, failure, now.Add(-2*time.Minute), nil, ptr("timeout"))
	// Another host's manager series must not be read.
	insertProbeSample(t, d, org, other, manager, now.Add(-1*time.Minute), ptr(7000.0), nil)

	item := rules.ItemKey{CheckKey: "web"}
	req := func(vantage, agg string, seconds int) rules.WindowRequest {
		return rules.WindowRequest{Key: item, Metric: "http.response_ms", Agg: agg, Seconds: seconds, Vantage: vantage}
	}
	var (
		managerAvg   = req("manager", "avg", 600)
		managerMin   = req("manager", "min", 600)
		managerMax   = req("manager", "max", 600)
		managerRate  = req("manager", "rate", 600)
		managerOne   = req("manager", "rate", 120)
		managerEmpty = req("manager", "avg", 30)
		agentAvg     = req(agent, "avg", 600)
		agentMax     = req(agent, "max", 600)
		gappedAvg    = req(gapped, "avg", 600)
		combinedAvg  = req("", "avg", 600)
		discrete     = rules.WindowRequest{Key: item, Metric: "http.failure", Agg: "avg", Seconds: 600, Vantage: "manager"}
	)
	reqs := []rules.WindowRequest{
		managerAvg, managerMin, managerMax, managerRate, managerOne, managerEmpty, agentAvg, agentMax, gappedAvg, combinedAvg, discrete,
	}
	got, err := store.Windows(context.Background(), rules.Due{OrgID: org, HostID: host}, reqs, now)
	if err != nil {
		t.Fatalf("Windows: %v", err)
	}
	want := map[rules.WindowRequest]float64{
		managerAvg:  300,
		managerMin:  100,
		managerMax:  600,
		managerRate: 500.0 / 600.0,
		managerOne:  0, // one sample: last == first
		agentAvg:    60,
		agentMax:    70,
		combinedAvg: 999,
	}
	for r, w := range want {
		v, ok := got[r]
		if !ok {
			t.Fatalf("%s(%s) from %q is missing", r.Agg, r.Metric, r.Vantage)
		}
		if math.Abs(v-w) > 1e-9 {
			t.Fatalf("%s(%s, %ds) from %q = %v, want %v", r.Agg, r.Metric, r.Seconds, r.Vantage, v, w)
		}
	}
	for _, r := range []rules.WindowRequest{managerEmpty, gappedAvg, discrete} {
		if v, ok := got[r]; ok {
			t.Fatalf("%s(%s, %ds) from %q = %v; a window holding no numeric sample has no entry", r.Agg, r.Metric, r.Seconds, r.Vantage, v)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("Windows returned %d entries, want %d: %+v", len(got), len(want), got)
	}
}

// TestVantageWindowUsesTheLookupIndex (R5): the per-vantage branch of the
// window statement reads probe_samples through probe_samples_lookup_idx
// (00098), which is why 3.140 needs no migration.
func TestVantageWindowUsesTheLookupIndex(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "vantage-window-plan")
	host := seedHost(t, d, org, "target")
	other := seedHost(t, d, org, "other")
	now := time.Now().UTC().Truncate(time.Minute)
	agent := uuid.Must(uuid.NewV7()).String()
	err := d.WithOrg(context.Background(), org, func(tx pgx.Tx) error {
		for _, h := range []uuid.UUID{host, other} {
			for _, v := range []string{"manager", agent} {
				if _, err := tx.Exec(context.Background(), `
					INSERT INTO probe_samples (at, org_id, host_id, check_key, vantage, item, metric, value)
					SELECT g, $1, $2, 'web', $3, '', m, 1
					FROM generate_series($4::timestamptz - interval '1 day', $4::timestamptz, interval '1 minute') g,
					     unnest(ARRAY['http.response_ms', 'http.up', 'http.status_code']) m`,
					org, h, v, now); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(context.Background(), `ANALYZE probe_samples`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = d.WithOrg(context.Background(), org, func(tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(context.Background(), "EXPLAIN (FORMAT JSON) "+rules.WindowStatement,
			org, host, []string{"web"}, []string{""}, []string{"http.response_ms"}, []string{"avg"},
			[]time.Time{now.Add(-5 * time.Minute)}, []float64{300}, rules.WindowValueBound, []string{agent},
		).Scan(&raw); err != nil {
			return err
		}
		if !strings.Contains(string(raw), "probe_samples_lookup_idx") {
			t.Fatalf("the per-vantage window does not use probe_samples_lookup_idx:\n%s", raw)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// windowRule is a host rule "avg(http.response_ms, 5m) > 500" at crit,
// per vantage when perVantage is set.
func windowRule(t *testing.T, d *db.DB, org, host uuid.UUID, perVantage bool) {
	t.Helper()
	r := hostRule(org, host)
	r.Name, r.CheckKey, r.Metric, r.Severity, r.For = "slow on average", "http", "http.response_ms", rules.SeverityCrit, 0
	r.PerVantage, r.Mode, r.Source = perVantage, "expression", "avg(http.response_ms, 5m) > 500"
	r.Trigger = rules.Node{Kind: rules.KindCompare, Op: ">", Args: []rules.Node{
		{Kind: rules.KindWindow, Name: "http.response_ms", Agg: "avg", Seconds: 300}, {Kind: rules.KindNumber, Num: 500},
	}}
	if err := rules.NewSQLStore(d).Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

// TestPerVantageWindowRuleJudgesEachVantage (R1, R4) through the ticker and
// the real store: each vantage is judged on its own five-minute average —
// the manager slow on average though its latest sample is fast, the agent
// fast though it missed rounds, a third agent whose window holds no
// sample ok rather than crit (the combined series' slow average never
// reaches it) — and the host's roll-up stays the combined verdict.
func TestPerVantageWindowRuleJudgesEachVantage(t *testing.T) {
	f := newVantageFixture(t)
	silent := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: uuid.Must(uuid.NewV7()).String()}
	insertProbeCurrent(t, f.d, f.org, f.host, silent, 100, f.now.Add(-10*time.Second))
	insertProbeSample(t, f.d, f.org, f.host, silent, f.now.Add(-30*time.Minute), ptr(9000.0), nil)
	insertSample(t, f.d, f.org, f.host, f.combined, f.now.Add(-time.Minute), ptr(9000.0), nil)
	insertProbeSample(t, f.d, f.org, f.host, f.slow, f.now.Add(-4*time.Minute), ptr(1200.0), nil)
	insertProbeSample(t, f.d, f.org, f.host, f.slow, f.now.Add(-2*time.Minute), ptr(900.0), nil)
	insertProbeSample(t, f.d, f.org, f.host, f.slow, f.now.Add(-time.Minute), ptr(300.0), nil)
	insertProbeSample(t, f.d, f.org, f.host, f.fast, f.now.Add(-4*time.Minute), ptr(80.0), nil)
	windowRule(t, f.d, f.org, f.host, true)

	got := f.tick(t)
	stored := f.stored(t)
	want := map[rules.Tuple]rules.State{
		f.combined: rules.StateOK, f.slow: rules.StateCrit, f.code: rules.StateOK, f.fast: rules.StateOK, silent: rules.StateOK,
	}
	if len(stored) != len(want) {
		t.Fatalf("stored states = %v, want %v", stored, want)
	}
	for tuple, state := range want {
		if stored[tuple] != state {
			t.Fatalf("stored states = %v, want %v", stored, want)
		}
	}
	if got.Host.State != rules.StateOK {
		t.Fatalf("roll-up = %+v, want ok: vantage states stay out of it", got.Host)
	}
}

// windowStatements is a pgx tracer counting the evaluator's window
// statement (EvalSQLStore.Windows).
type windowStatements struct{ n atomic.Int64 }

func (c *windowStatements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(strings.TrimSpace(data.SQL), "-- name: EvalWindows ") {
		c.n.Add(1)
	}
	return ctx
}

func (c *windowStatements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestWindowStatementsOnlyForWindowedRules (R2): an organization without a
// windowed per-vantage rule issues no window statement for its vantages —
// none at all without windows, though per-vantage rules judge the host —
// and a windowed per-vantage rule costs one statement per evaluated host,
// the same one a combined window rule already pays.
func TestWindowStatementsOnlyForWindowedRules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f vantageFixture)
		want  int64
	}{
		{"combined rule without a window", func(t *testing.T, f vantageFixture) { slowRule(t, f.d, f.org, f.host, false) }, 0},
		{"per-vantage rule without a window", func(t *testing.T, f vantageFixture) { slowRule(t, f.d, f.org, f.host, true) }, 0},
		{"a disabled windowed per-vantage rule", func(t *testing.T, f vantageFixture) {
			slowRule(t, f.d, f.org, f.host, true)
			windowRule(t, f.d, f.org, f.host, true)
			if _, err := f.d.Pool().Exec(context.Background(),
				`UPDATE check_rules SET enabled = false WHERE org_id = $1 AND name = 'slow on average'`, f.org); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"combined window rule", func(t *testing.T, f vantageFixture) { windowRule(t, f.d, f.org, f.host, false) }, 1},
		{"windowed per-vantage rule", func(t *testing.T, f vantageFixture) { windowRule(t, f.d, f.org, f.host, true) }, 1},
		{"combined and per-vantage windows", func(t *testing.T, f vantageFixture) {
			windowRule(t, f.d, f.org, f.host, false)
			windowRule(t, f.d, f.org, f.host, true)
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counter := &windowStatements{}
			f := newVantageFixtureOn(t, testdb.OpenTraced(t, counter))
			tc.setup(t, f)
			counter.n.Store(0)
			f.tick(t)
			if got := counter.n.Load(); got != tc.want {
				t.Fatalf("window statements = %d, want %d", got, tc.want)
			}
		})
	}
}
