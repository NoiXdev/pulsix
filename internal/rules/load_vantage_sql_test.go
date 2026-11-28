package rules_test

import (
	"context"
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

// insertProbeCurrent writes one vantage point's current reading, the probe
// runner's and the agent ingest's own output (probe_current, 3.13a).
func insertProbeCurrent(t *testing.T, d *db.DB, org, host uuid.UUID, tuple rules.Tuple, value float64, at time.Time) {
	t.Helper()
	if err := gen.New(d.Pool()).UpsertProbeCurrent(context.Background(), gen.UpsertProbeCurrentParams{
		OrgID: org, HostID: host, CheckKey: tuple.CheckKey, Vantage: tuple.Vantage, Item: tuple.Item,
		Metric: tuple.Metric, Value: &value, At: at, Now: at,
	}); err != nil {
		t.Fatal(err)
	}
}

// slowRule is a host rule "http.response_ms > 500" at crit, per vantage
// when perVantage is set.
func slowRule(t *testing.T, d *db.DB, org, host uuid.UUID, perVantage bool) {
	t.Helper()
	r := hostRule(org, host)
	r.Name, r.CheckKey, r.Metric, r.Severity, r.For = "slow", "http", "http.response_ms", rules.SeverityCrit, 0
	r.PerVantage, r.Source = perVantage, "http.response_ms > 500"
	r.Trigger = rules.Node{Kind: rules.KindCompare, Op: ">", Args: []rules.Node{
		{Kind: rules.KindMetric, Name: "http.response_ms"}, {Kind: rules.KindNumber, Num: 500},
	}}
	if err := rules.NewSQLStore(d).Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

// vantageFixture is a host whose synthetic check "web" reads 100 ms
// combined, 900 ms from the manager (with a status code beside it) and
// 80 ms from an agent.
type vantageFixture struct {
	d                    *db.DB
	org, host            uuid.UUID
	now                  time.Time
	combined, slow, fast rules.Tuple
	code                 rules.Tuple
}

func newVantageFixture(t *testing.T) vantageFixture {
	return newVantageFixtureOn(t, testdb.Open(t))
}

func newVantageFixtureOn(t *testing.T, d *db.DB) vantageFixture {
	org := seedOrg(t, d, "vantage-rules")
	host := seedHost(t, d, org, "target")
	f := vantageFixture{
		d: d, org: org, host: host, now: time.Now().UTC().Truncate(time.Microsecond),
		combined: rules.Tuple{CheckKey: "web", Metric: "http.response_ms"},
		slow:     rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"},
		fast:     rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: uuid.Must(uuid.NewV7()).String()},
		code:     rules.Tuple{CheckKey: "web", Metric: "http.status_code", Vantage: "manager"},
	}
	insertCurrent(t, d, org, host, f.combined, ptr(100.0), nil, f.now.Add(-10*time.Second), "")
	insertProbeCurrent(t, d, org, host, f.slow, 900, f.now.Add(-10*time.Second))
	insertProbeCurrent(t, d, org, host, f.code, 200, f.now.Add(-10*time.Second))
	insertProbeCurrent(t, d, org, host, f.fast, 80, f.now.Add(-10*time.Second))
	return f
}

// tick runs one evaluation of the fixture's host and returns what the
// alert sink was handed.
func (f vantageFixture) tick(t *testing.T) rules.AlertInput {
	t.Helper()
	markDirty(t, f.d, f.org, f.host)
	checks := fixedChecks{intervals: map[string]time.Duration{"web": time.Minute}, synthetic: map[string]bool{"web": true}}
	sink := &fakeSink{}
	tk := rules.NewTicker(rules.NewEvalSQLStore(f.d, checks, items.NewSQLStore(f.d), testAgentWindow, discard()), sink,
		rules.WithTickerClock(func() time.Time { return f.now }), rules.WithTickerLogger(discard()))
	if n, err := tk.Tick(context.Background()); err != nil || n != 1 {
		t.Fatalf("Tick = %d, %v; want one host evaluated", n, err)
	}
	if len(sink.calls) != 1 {
		t.Fatalf("sink called %d times, want once", len(sink.calls))
	}
	return sink.calls[0]
}

func (f vantageFixture) stored(t *testing.T) map[rules.Tuple]rules.State {
	t.Helper()
	states, err := rules.NewSQLStore(f.d).StatesForHost(context.Background(), f.org, f.host)
	if err != nil {
		t.Fatal(err)
	}
	out := map[rules.Tuple]rules.State{}
	for _, st := range states {
		out[st.Tuple] = st.State
	}
	return out
}

// TestLoadReadsVantageTuples (backlog 3.77, R6, R7, R8): with a per-vantage
// rule the host's probe_current rows are judged, each vantage on its own
// values — the manager crit, the agent ok, the manager's status code (a
// sibling of a judged item) ok — the combined tuple by the combined rules
// alone, and the host's roll-up stays the combined verdict. Once the
// agent's rows are pruned its stored state goes.
func TestLoadReadsVantageTuples(t *testing.T) {
	f := newVantageFixture(t)
	slowRule(t, f.d, f.org, f.host, true)

	got := f.tick(t)
	want := map[rules.Tuple]rules.State{
		f.combined: rules.StateOK, f.slow: rules.StateCrit, f.fast: rules.StateOK, f.code: rules.StateOK,
	}
	if stored := f.stored(t); len(stored) != len(want) || stored[f.slow] != rules.StateCrit || stored[f.fast] != rules.StateOK ||
		stored[f.code] != rules.StateOK || stored[f.combined] != rules.StateOK {
		t.Fatalf("stored states = %v, want %v", stored, want)
	}
	if got.Host.State != rules.StateOK {
		t.Fatalf("roll-up = %+v, want ok: vantage states stay out of it", got.Host)
	}

	if _, err := f.d.Pool().Exec(context.Background(), `DELETE FROM probe_current WHERE host_id = $1 AND vantage = $2`, f.host, f.fast.Vantage); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Second)
	f.tick(t)
	if stored := f.stored(t); len(stored) != 3 {
		t.Fatalf("stored states = %v, want the pruned agent's gone", stored)
	} else if _, kept := stored[f.fast]; kept {
		t.Fatalf("stored states = %v, want no state of the pruned agent", stored)
	}
}

// TestLoadSkipsVantagesWithoutPerVantageRule (R1, R6): with only a combined
// rule the vantage rows are not judged at all — no vantage state is
// written, and the combined rule judges the combined value only.
func TestLoadSkipsVantagesWithoutPerVantageRule(t *testing.T) {
	f := newVantageFixture(t)
	slowRule(t, f.d, f.org, f.host, false)

	got := f.tick(t)
	if len(got.States) != 1 || got.States[0].Tuple != f.combined || got.States[0].State != rules.StateOK {
		t.Fatalf("states = %+v, want the combined tuple alone, ok", got.States)
	}
	if stored := f.stored(t); len(stored) != 1 {
		t.Fatalf("stored states = %v, want the combined one alone", stored)
	}
}

// TestRuleStoreKeepsPerVantage: per_vantage and the vantage filter
// round-trip through create, read and update.
func TestRuleStoreKeepsPerVantage(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "vantage-store")
	host := seedHost(t, d, org, "h")
	st := rules.NewSQLStore(d)
	scoped := db.WithOrgScope(context.Background(), org)
	r := hostRule(org, host)
	r.CheckKey, r.Metric, r.PerVantage, r.Vantage = "http", "http.response_ms", true, "manager"
	if err := st.Create(scoped, r); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(scoped, org, r.ID)
	if err != nil || !got.PerVantage || got.Vantage != "manager" {
		t.Fatalf("Get = %+v, %v; want per_vantage and the manager", got, err)
	}
	r.Vantage = ""
	if err := st.Update(scoped, r); err != nil {
		t.Fatal(err)
	}
	if got, err = st.Get(scoped, org, r.ID); err != nil || !got.PerVantage || got.Vantage != "" {
		t.Fatalf("Get after update = %+v, %v; want per_vantage for every vantage", got, err)
	}
}

// probeCurrentReads is a pgx tracer counting the evaluator's per-vantage
// read (ListHostProbeCurrent).
type probeCurrentReads struct{ n atomic.Int64 }

func (c *probeCurrentReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(strings.TrimSpace(data.SQL), "-- name: ListHostProbeCurrent ") {
		c.n.Add(1)
	}
	return ctx
}

func (c *probeCurrentReads) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestLoadReadsVantagesOnlyForPerVantageRules (backlog 3.77 R6, fix round
// 1, finding 5): an organization whose rules judge only combined values
// issues no per-vantage read at all, though its host has vantage rows; one
// enabled per-vantage rule costs exactly one read per evaluated host, and
// a disabled one none.
func TestLoadReadsVantagesOnlyForPerVantageRules(t *testing.T) {
	for _, tc := range []struct {
		name       string
		perVantage bool
		disabled   bool
		want       int64
	}{
		{"combined rules only", false, false, 0},
		{"a disabled per-vantage rule", true, true, 0},
		{"a per-vantage rule", true, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counter := &probeCurrentReads{}
			f := newVantageFixtureOn(t, testdb.OpenTraced(t, counter))
			slowRule(t, f.d, f.org, f.host, tc.perVantage)
			if tc.disabled {
				if _, err := f.d.Pool().Exec(context.Background(), `UPDATE check_rules SET enabled = false WHERE org_id = $1`, f.org); err != nil {
					t.Fatal(err)
				}
			}
			counter.n.Store(0)
			f.tick(t)
			if got := counter.n.Load(); got != tc.want {
				t.Fatalf("ListHostProbeCurrent ran %d times, want %d", got, tc.want)
			}
		})
	}
}
