package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/rules"
)

// stmtCounter is a pgx tracer counting the statements a pool runs while
// it is on, by sqlc query name (or the statement's first words when it
// has none), and the round trips they took: a statement sent on its own
// is one, a batch (the org scope sends begin, set_config, the statement
// and commit as one, internal/db/scope.go) is one for all of its
// statements. Backlog 3.32's measurement.
type stmtCounter struct {
	on         atomic.Bool
	mu         sync.Mutex
	counts     map[string]int
	roundTrips int
}

func newStmtCounter() *stmtCounter { return &stmtCounter{counts: map[string]int{}} }

func (c *stmtCounter) count(sql string, roundTrip bool) {
	if !c.on.Load() {
		return
	}
	name := stmtName(sql)
	if strings.HasPrefix(name, "SET ROLE") {
		return // a new pool connection's own setup, not the path's work
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts[name]++
	if roundTrip {
		c.roundTrips++
	}
}

func (c *stmtCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	c.count(data.SQL, true)
	return ctx
}

func (c *stmtCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (c *stmtCounter) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	if c.on.Load() {
		c.mu.Lock()
		c.roundTrips++
		c.mu.Unlock()
	}
	return ctx
}

func (c *stmtCounter) TraceBatchQuery(_ context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	c.count(data.SQL, false)
}

func (c *stmtCounter) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// measure counts the statements fn runs, and their round trips.
func (c *stmtCounter) measure(fn func()) (map[string]int, int) {
	c.mu.Lock()
	c.counts, c.roundTrips = map[string]int{}, 0
	c.mu.Unlock()
	c.on.Store(true)
	fn()
	c.on.Store(false)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int, len(c.counts))
	for k, v := range c.counts {
		out[k] = v
	}
	return out, c.roundTrips
}

// stmtName is a statement's sqlc name, or its first words.
func stmtName(sql string) string {
	s := strings.TrimSpace(sql)
	if rest, ok := strings.CutPrefix(s, "-- name: "); ok {
		if name, _, ok := strings.Cut(rest, " "); ok {
			return name
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 48 {
		s = s[:48]
	}
	return s
}

func total(counts map[string]int) int {
	n := 0
	for _, v := range counts {
		n += v
	}
	return n
}

// evalFleet is one organization of the evaluation fixture.
type evalFleet struct {
	org     uuid.UUID
	cluster uuid.UUID
	hosts   map[string]uuid.UUID // by name
	names   map[uuid.UUID]string
}

// fleetSpec shapes seedEvalFleet's organization.
type fleetSpec struct {
	slug   string
	hosts  int // ordinary hosts, besides the three Proxmox nodes
	groups int // monitoring groups, each selecting role=r<i> and binding a disk check
	// cpuCrit is the threshold of an extra organization rule on
	// cpu.used_pct (crit, no duration), so two fleets can differ in what
	// judges them.
	cpuCrit float64
}

// seedEvalFleet builds one organization: the seeded checks and rules,
// spec.groups monitoring groups (each binding one check of its own and
// one group rule), spec.hosts monitored hosts spread over the groups with
// cpu, memory and disk readings, and a three-node Proxmox cluster whose
// nodes report a lost quorum and an offline member — the cluster pass's
// two kinds of merged subject. Every host's cursor exists but is clean.
func seedEvalFleet(t *testing.T, d *db.DB, spec fleetSpec, now time.Time) evalFleet {
	t.Helper()
	ctx := context.Background()
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: spec.slug, Name: spec.slug})
	if err != nil {
		t.Fatal(err)
	}
	f := evalFleet{org: org.ID, hosts: map[string]uuid.UUID{}, names: map[uuid.UUID]string{}}
	scoped := db.WithOrgScope(ctx, org.ID)
	hostsSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	checksSvc := checks.NewService(checks.NewSQLStore(d),
		checks.WithMatcher(NewChecksHostMatcher(hostsSvc)), checks.WithHostRoster(NewChecksHostRoster(hostsSvc)))
	rulesSvc := rules.NewService(rules.NewSQLStore(d))
	if err := checksSvc.SeedForOrg(scoped, org.ID); err != nil {
		t.Fatal(err)
	}
	if err := rulesSvc.SeedForOrg(scoped, org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := rulesSvc.Create(scoped, org.ID, rules.RuleInput{
		Name: "cpu high", Enabled: true, Scope: rules.ScopeOrg, Metric: "cpu.used_pct", Severity: rules.SeverityCrit, Mode: "form",
		Form: &rules.Form{Metric: "cpu.used_pct", Op: ">=", Value: spec.cpuCrit},
	}); err != nil {
		t.Fatalf("create cpu rule: %v", err)
	}
	zone, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}

	for g := range spec.groups {
		grp, err := checksSvc.CreateGroup(scoped, org.ID, checks.GroupInput{Name: fmt.Sprintf("r%d", g), Selector: fmt.Sprintf("role=r%d", g), Priority: g})
		if err != nil {
			t.Fatalf("create group: %v", err)
		}
		if _, err := checksSvc.CreateDefinition(scoped, org.ID, checks.DefinitionInput{
			Key: fmt.Sprintf("disk-r%d", g), Plugin: checks.PluginDisk, Interval: 5 * time.Minute, Enabled: true,
			BindingKind: checks.BindingGroup, GroupID: &grp.ID,
		}); err != nil {
			t.Fatalf("create group definition: %v", err)
		}
		gid := grp.ID
		if _, err := rulesSvc.Create(scoped, org.ID, rules.RuleInput{
			Name: fmt.Sprintf("disk r%d", g), Enabled: true, Scope: rules.ScopeGroup, GroupID: &gid,
			Metric: "disk.used_pct", Severity: rules.SeverityCrit, Mode: "form",
			Form: &rules.Form{Metric: "disk.used_pct", Op: ">=", Value: float64(70 + 5*g)},
		}); err != nil {
			t.Fatalf("create group rule: %v", err)
		}
	}
	pveGroup, err := checksSvc.CreateGroup(scoped, org.ID, checks.GroupInput{Name: "pve", Selector: "role=pve"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checksSvc.CreateDefinition(scoped, org.ID, checks.DefinitionInput{
		Key: checks.PluginProxmox, Plugin: checks.PluginProxmox, Interval: time.Minute, Enabled: true,
		BindingKind: checks.BindingGroup, GroupID: &pveGroup.ID,
	}); err != nil {
		t.Fatalf("create proxmox definition: %v", err)
	}

	report := func(host uuid.UUID, key, item, metric string, v float64) {
		t.Helper()
		if err := q.UpsertCheckCurrent(ctx, gen.UpsertCheckCurrentParams{
			OrgID: org.ID, HostID: host, CheckKey: key, Item: item, Metric: metric, Value: &v, At: now.Add(-10 * time.Second),
		}); err != nil {
			t.Fatalf("upsert current: %v", err)
		}
	}
	addHost := func(name, role string) uuid.UUID {
		t.Helper()
		h, err := q.CreateHost(ctx, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: name, Facts: []byte(`{}`), Monitored: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: h.ID, OrgID: org.ID, Key: "role", Value: role, Source: "manual"}); err != nil {
			t.Fatal(err)
		}
		if err := q.MarkHostDirty(ctx, gen.MarkHostDirtyParams{OrgID: org.ID, HostID: h.ID}); err != nil {
			t.Fatal(err)
		}
		f.hosts[name], f.names[h.ID] = h.ID, name
		return h.ID
	}
	for i := range spec.hosts {
		g := 0
		if spec.groups > 0 {
			g = i % spec.groups
		}
		h := addHost(fmt.Sprintf("host-%03d", i), fmt.Sprintf("r%d", g))
		report(h, checks.PluginCPU, "", "cpu.used_pct", float64((i*37)%100))
		report(h, checks.PluginMemory, "", "mem.used_pct", float64((i*7)%100))
		report(h, checks.PluginDisk, "/", "disk.used_pct", float64((i*13)%100))
		if spec.groups > 0 {
			report(h, fmt.Sprintf("disk-r%d", g), "/data", "disk.used_pct", float64((i*17)%100))
		}
	}

	f.cluster = uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', $3, 'lab')`,
		f.cluster, org.ID, "sha256:"+f.cluster.String()); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"pve1", "pve2", "pve3"} {
		h := addHost(node, "pve")
		if _, err := d.Pool().Exec(ctx, `INSERT INTO virt_nodes (host_id, org_id, cluster_id, name, check_key, reported_at) VALUES ($1, $2, $3, $4, 'proxmox', now())`,
			h, org.ID, f.cluster, node); err != nil {
			t.Fatal(err)
		}
		report(h, checks.PluginProxmox, "cluster", "pve.quorate", 0)
		report(h, checks.PluginProxmox, "member/pve3", "pve.online", 0)
	}
	// Every cursor is clean until a test marks the hosts it evaluates, and
	// the claim takes an organization's hosts in name order: the cluster
	// pass's detail text names the reporters the opening node saw, so two
	// runs compare only when their nodes are evaluated in the same order.
	if _, err := d.Pool().Exec(ctx, `
		UPDATE check_eval_cursor c SET dirty_at = 'epoch',
			next_due_at = now() + interval '1 hour' + o.rank * interval '1 second'
		FROM (SELECT id, row_number() OVER (ORDER BY name) AS rank FROM hosts WHERE org_id = $1) o
		WHERE c.host_id = o.id`, org.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

// markDue makes every host of f due now.
func (f evalFleet) markDue(t *testing.T, d *db.DB) {
	t.Helper()
	if _, err := d.Pool().Exec(context.Background(), `UPDATE check_eval_cursor SET dirty_at = now(), retry_after = NULL WHERE org_id = $1`, f.org); err != nil {
		t.Fatal(err)
	}
}

// evalPath is which resolve the evaluator's check context runs on.
type evalPath int

const (
	// perHostPath is the evaluation's resolve before backlog 3.32:
	// ResolveHostWithLocal and GroupsForHost, uncached, each loading the
	// organization's inputs for the one host.
	perHostPath evalPath = iota
	// batchedPath is Build's wiring: ResolveForEvaluation over the resolve
	// generation cache, whose age is measured on the test's clock.
	batchedPath
)

// legacyHostChecks is rules.HostChecks as it was before backlog 3.32.
type legacyHostChecks struct{ svc *checks.Service }

func (l legacyHostChecks) ContextForHost(ctx context.Context, orgID, hostID uuid.UUID) (rules.CheckContext, error) {
	set, err := l.svc.ResolveHostWithLocal(ctx, orgID, hostID)
	if err != nil {
		return rules.CheckContext{}, err
	}
	groups, err := l.svc.GroupsForHost(ctx, orgID, hostID)
	if err != nil {
		return rules.CheckContext{}, err
	}
	return checkContextOf(set, groups), nil
}

// evalTicker is the ticker over d on the given resolve path, with the
// clock and batch given.
func evalTicker(d *db.DB, path evalPath, batch int, clock func() time.Time) *rules.Ticker {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	hostsSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	store := checks.NewSQLStore(d)
	opts := []checks.Option{
		checks.WithMatcher(NewChecksHostMatcher(hostsSvc)), checks.WithHostRoster(NewChecksHostRoster(hostsSvc)),
		checks.WithLocalChecks(NewChecksLocalChecks(agents.NewService(agents.NewSQLStore(d)))),
	}
	if path == batchedPath {
		opts = append(opts, checks.WithResolveCache(store, checks.DefaultResolveCacheMaxAge), checks.WithClock(clock))
	}
	checksSvc := checks.NewService(store, opts...)
	hostChecks := NewRulesHostChecks(checksSvc)
	if path == perHostPath {
		hostChecks = legacyHostChecks{svc: checksSvc}
	}
	alertsSvc := alerts.NewService(alerts.NewSQLStore(d), clock)
	alertsSvc.SetDetailSource(NewAlertDetails(store, checksSvc), quiet)
	return rules.NewTicker(
		rules.NewEvalSQLStore(d, hostChecks, items.NewSQLStore(d), rulesAgentWindow(), quiet),
		alertsSvc, rules.WithTickerClock(clock), rules.WithTickerLogger(quiet), rules.WithBatch(batch))
}

// TestEvaluationTickReadsOrganizationInputsOnce (backlog 3.32) measures
// one tick over a 200-host organization with five monitoring groups and
// the seeded rules: the statements it runs, per host and by name. The
// organization's own inputs — its monitored hosts, its resolve bundle
// (definitions, groups, one selector expansion per group) and its rules —
// are read once for the tick, not once per host; a second tick, with
// nothing written in between, reads the resolve inputs not at all.
func TestEvaluationTickReadsOrganizationInputsOnce(t *testing.T) {
	counter := newStmtCounter()
	d := testdb.OpenTraced(t, counter)
	now := time.Now().UTC().Truncate(time.Second)
	f := seedEvalFleet(t, d, fleetSpec{slug: "eval-fleet", hosts: 197, groups: 5, cpuCrit: 80}, now)
	clock := func() time.Time { return now }
	ticker := evalTicker(d, batchedPath, rules.DefaultEvalBatch, clock)

	tick := func(label string) map[string]int {
		t.Helper()
		f.markDue(t, d)
		var n int
		start := time.Now()
		counts, trips := counter.measure(func() {
			var err error
			if n, err = ticker.Tick(context.Background()); err != nil {
				t.Fatalf("tick: %v", err)
			}
		})
		elapsed := time.Since(start)
		if n != 200 {
			t.Fatalf("%s: tick evaluated %d hosts, want 200", label, n)
		}
		t.Logf("%s: %d statements in %d round trips for %d hosts (%.1f and %.1f per host) in %v",
			label, total(counts), trips, n, float64(total(counts))/float64(n), float64(trips)/float64(n), elapsed)
		for _, name := range sortedNames(counts) {
			t.Logf("  %5d  %s", counts[name], name)
		}
		return counts
	}

	first := tick("cold tick")
	orgReads := []string{"ListRules", "ListCheckDefinitions", "ListMonitoringGroups", "ListAllHosts"}
	for _, name := range orgReads {
		if first[name] > 1 {
			t.Errorf("cold tick: %s ran %d times, want at most once for the organization", name, first[name])
		}
	}
	// Within the cache's age limit on its own (injected) clock, so only
	// the resolve generation decides whether the inputs are reloaded.
	now = now.Add(checks.DefaultResolveCacheMaxAge / 2)
	second := tick("warm tick")
	for _, name := range []string{"ListCheckDefinitions", "ListMonitoringGroups", "ListAllHosts"} {
		if second[name] != 0 {
			t.Errorf("warm tick: %s ran %d times, want none with nothing written", name, second[name])
		}
	}
	if second["ListRules"] > 1 {
		t.Errorf("warm tick: ListRules ran %d times, want at most once", second["ListRules"])
	}
}

func sortedNames(counts map[string]int) []string {
	out := make([]string, 0, len(counts))
	for k := range counts {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := counts[b] - counts[a]; c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return out
}
