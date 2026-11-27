package checks_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// fakeGenerations is the checks.ResolveGenerations test double: one token
// per organization, set by the test as a write would.
type fakeGenerations struct {
	mu    sync.Mutex
	gen   map[uuid.UUID]uuid.UUID
	err   error
	calls int
}

func (f *fakeGenerations) ResolveGeneration(_ context.Context, org uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return uuid.Nil, f.err
	}
	return f.gen[org], nil
}

// write replaces org's token, as the database's triggers do on a write.
func (f *fakeGenerations) write(org uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gen[org] = uuid.New()
}

// countingRoster counts the loads (every load reads the roster once) and
// runs onLoad, when set, inside one — the window in which a write commits
// during a load.
type countingRoster struct {
	*fakeHostRoster
	loads  int
	onLoad func()
}

func (r *countingRoster) MonitoredHosts(ctx context.Context, org uuid.UUID) ([]uuid.UUID, error) {
	r.loads++
	if r.onLoad != nil {
		r.onLoad()
	}
	return r.fakeHostRoster.MonitoredHosts(ctx, org)
}

// cacheFixture is an organization with an organization-wide definition, a
// group binding a second one to web, two monitored hosts (web and db) and
// an unmonitored one, on a clock the test moves.
type cacheFixture struct {
	store              *fakeStore
	matcher            *fakeGroupMatcher
	roster             *countingRoster
	gens               *fakeGenerations
	org, web, db, idle uuid.UUID
	now                time.Time
	svc                *checks.Service
}

func newCacheFixture(t *testing.T, cached bool) *cacheFixture {
	t.Helper()
	store, matcher, roster, org := newResolverFixture()
	f := &cacheFixture{
		store: store, matcher: matcher, roster: &countingRoster{fakeHostRoster: roster},
		gens: &fakeGenerations{gen: map[uuid.UUID]uuid.UUID{}}, org: org,
		web: uuid.New(), db: uuid.New(), idle: uuid.New(), now: fixedTime(1),
	}
	f.gens.gen[org] = uuid.New()
	roster.monitored[f.web], roster.monitored[f.db] = true, true
	g := putGroup(store, checks.Group{OrgID: org, Name: "web", Selector: "role=web", CreatedAt: fixedTime(0), UpdatedAt: fixedTime(0)})
	matcher.bySelector["role=web"] = []uuid.UUID{f.web}
	putDef(store, checks.Definition{OrgID: org, Key: "cpu", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingOrg})
	putDef(store, checks.Definition{OrgID: org, Key: "disk", Plugin: checks.PluginDisk, Interval: time.Minute, Enabled: true,
		BindingKind: checks.BindingGroup, GroupID: &g.ID})
	opts := []checks.Option{checks.WithMatcher(matcher), checks.WithHostRoster(f.roster), checks.WithClock(func() time.Time { return f.now })}
	if cached {
		opts = append(opts, checks.WithResolveCache(f.gens, time.Minute))
	}
	f.svc = checks.NewService(store, opts...)
	return f
}

func (f *cacheFixture) resolve(t *testing.T, host uuid.UUID) checks.ResolvedSet {
	t.Helper()
	rs, err := f.svc.ResolveHostCached(ctx, f.org, host)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func keysOf(rs checks.ResolvedSet) []string {
	out := make([]string, len(rs.Checks))
	for i, c := range rs.Checks {
		out[i] = c.Key
	}
	return out
}

// TestResolveHostCachedLoadsOncePerGeneration (backlog 3.19): heartbeats of
// a converged fleet read the token every time and the organization's
// inputs once.
func TestResolveHostCachedLoadsOncePerGeneration(t *testing.T) {
	f := newCacheFixture(t, true)
	for range 10 {
		f.resolve(t, f.web)
		f.resolve(t, f.db)
	}
	if f.roster.loads != 1 || f.matcher.calls != 1 {
		t.Fatalf("loads = %d, selector expansions = %d over 20 heartbeats, want 1 each", f.roster.loads, f.matcher.calls)
	}
	if f.gens.calls != 20 {
		t.Fatalf("generation reads = %d, want one per heartbeat (20)", f.gens.calls)
	}
}

// TestResolveHostCachedReloadsWhenTheGenerationMoves: a write anywhere
// (through this manager or another) replaces the token, and the next
// heartbeat resolves against the new inputs.
func TestResolveHostCachedReloadsWhenTheGenerationMoves(t *testing.T) {
	f := newCacheFixture(t, true)
	if got := keysOf(f.resolve(t, f.db)); len(got) != 1 {
		t.Fatalf("db resolves %v, want cpu only", got)
	}
	putDef(f.store, checks.Definition{OrgID: f.org, Key: "mem", Plugin: checks.PluginMemory, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingOrg})
	f.gens.write(f.org)
	if got := keysOf(f.resolve(t, f.db)); len(got) != 2 {
		t.Fatalf("after the write db resolves %v, want cpu and mem", got)
	}
	if f.roster.loads != 2 {
		t.Fatalf("loads = %d, want 2", f.roster.loads)
	}
}

// TestResolveHostCachedRereadsAWriteDuringItsLoad: the token is read before
// the inputs, so a write that commits while they load leaves the entry
// under the older token, and the next heartbeat loads again.
func TestResolveHostCachedRereadsAWriteDuringItsLoad(t *testing.T) {
	f := newCacheFixture(t, true)
	f.roster.onLoad = func() {
		f.roster.onLoad = nil
		putDef(f.store, checks.Definition{OrgID: f.org, Key: "mem", Plugin: checks.PluginMemory, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingOrg})
		f.gens.write(f.org)
	}
	f.resolve(t, f.db)
	if got := keysOf(f.resolve(t, f.db)); len(got) != 2 {
		t.Fatalf("the heartbeat after a write during the load resolves %v, want cpu and mem", got)
	}
	if f.roster.loads != 2 {
		t.Fatalf("loads = %d, want 2", f.roster.loads)
	}
}

// TestResolveHostCachedReloadsAfterItsMaxAge: the safety net — inputs
// older than the max age are loaded again although the token did not
// move, and so are inputs loaded "in the future" of a clock that stepped
// back.
func TestResolveHostCachedReloadsAfterItsMaxAge(t *testing.T) {
	f := newCacheFixture(t, true)
	f.resolve(t, f.web)
	f.now = f.now.Add(59 * time.Second)
	f.resolve(t, f.web)
	if f.roster.loads != 1 {
		t.Fatalf("loads within the max age = %d, want 1", f.roster.loads)
	}
	f.now = f.now.Add(time.Second)
	f.resolve(t, f.web)
	if f.roster.loads != 2 {
		t.Fatalf("loads at the max age = %d, want 2", f.roster.loads)
	}
	f.now = f.now.Add(-time.Hour)
	f.resolve(t, f.web)
	if f.roster.loads != 3 {
		t.Fatalf("loads after the clock stepped back = %d, want 3", f.roster.loads)
	}
}

// TestResolveHostCachedAgreesWithResolveHost: for every kind of host —
// matched by a group, not matched, unmonitored, unknown — the cached
// answer is ResolveHost's, version included.
func TestResolveHostCachedAgreesWithResolveHost(t *testing.T) {
	f := newCacheFixture(t, true)
	for name, host := range map[string]uuid.UUID{"group member": f.web, "org only": f.db, "unmonitored": f.idle, "unknown": uuid.New()} {
		want, err := f.svc.ResolveHost(ctx, f.org, host)
		if err != nil {
			t.Fatal(err)
		}
		got := f.resolve(t, host)
		if got.Version != want.Version || got.HostID != want.HostID || len(got.Checks) != len(want.Checks) ||
			len(got.Synthetic) != len(want.Synthetic) || len(got.Local) != 0 {
			t.Fatalf("%s: cached %+v, want %+v", name, got, want)
		}
		for i := range want.Checks {
			if got.Checks[i].Key != want.Checks[i].Key || got.Checks[i].Source != want.Checks[i].Source {
				t.Fatalf("%s: cached check %d = %+v, want %+v", name, i, got.Checks[i], want.Checks[i])
			}
		}
	}
}

// TestResolveHostCachedWithoutTheCacheResolvesEveryTime: a Service built
// without WithResolveCache answers ResolveHostCached exactly as
// ResolveHost, loading every time.
func TestResolveHostCachedWithoutTheCacheResolvesEveryTime(t *testing.T) {
	f := newCacheFixture(t, false)
	for range 3 {
		f.resolve(t, f.web)
	}
	if f.roster.loads != 3 || f.gens.calls != 0 {
		t.Fatalf("loads = %d, generation reads = %d, want 3 and 0", f.roster.loads, f.gens.calls)
	}
}

// TestResolveHostCachedFailsWithoutItsGeneration: a token that cannot be
// read is the heartbeat's resolve failure (logged, retried by the next
// heartbeat), never an answer from inputs whose currency is unknown.
func TestResolveHostCachedFailsWithoutItsGeneration(t *testing.T) {
	f := newCacheFixture(t, true)
	f.resolve(t, f.web)
	f.gens.err = errors.New("db down")
	if _, err := f.svc.ResolveHostCached(ctx, f.org, f.web); err == nil {
		t.Fatal("a failed generation read answered from the cache")
	}
}

// TestResolveHostCachedKeepsOrganizationsApart: each organization has its
// own entry and token.
func TestResolveHostCachedKeepsOrganizationsApart(t *testing.T) {
	f := newCacheFixture(t, true)
	other := uuid.New()
	f.gens.gen[other] = uuid.New()
	f.resolve(t, f.web)
	if _, err := f.svc.ResolveHostCached(ctx, other, f.web); err != nil {
		t.Fatal(err)
	}
	f.resolve(t, f.web)
	if f.roster.loads != 2 {
		t.Fatalf("loads = %d, want one per organization", f.roster.loads)
	}
}

// BenchmarkResolveHost and BenchmarkResolveHostCached compare one
// heartbeat's resolve in an organization of 1 000 monitored hosts, five
// groups and 25 definitions, inputs held in memory: the uncached figure
// leaves out the database round trips the production resolve also pays
// (28.3 ms measured, backlog 3.19), the cached one is the whole cost
// besides the token's read.
func BenchmarkResolveHost(b *testing.B)       { benchmarkResolve(b, false) }
func BenchmarkResolveHostCached(b *testing.B) { benchmarkResolve(b, true) }

func benchmarkResolve(b *testing.B, cached bool) {
	store, matcher, roster, org := newResolverFixture()
	hosts := make([]uuid.UUID, 1000)
	for i := range hosts {
		hosts[i] = uuid.New()
		roster.monitored[hosts[i]] = true
	}
	for g := range 5 {
		sel := "role=r" + strconv.Itoa(g)
		grp := putGroup(store, checks.Group{OrgID: org, Name: sel, Selector: sel, Priority: g, CreatedAt: fixedTime(g), UpdatedAt: fixedTime(g)})
		matcher.bySelector[sel] = hosts[g*200 : (g+1)*200]
		for d := range 4 {
			putDef(store, checks.Definition{OrgID: org, Key: "k" + strconv.Itoa(d), Plugin: checks.PluginCPU, Interval: time.Minute,
				Enabled: true, BindingKind: checks.BindingGroup, GroupID: &grp.ID})
		}
	}
	for d := range 5 {
		putDef(store, checks.Definition{OrgID: org, Key: "o" + strconv.Itoa(d), Plugin: checks.PluginCPU, Interval: time.Minute,
			Enabled: true, BindingKind: checks.BindingOrg})
	}
	opts := []checks.Option{checks.WithMatcher(matcher), checks.WithHostRoster(roster)}
	if cached {
		opts = append(opts, checks.WithResolveCache(&fakeGenerations{gen: map[uuid.UUID]uuid.UUID{org: uuid.New()}}, time.Minute))
	}
	svc := checks.NewService(store, opts...)
	b.ResetTimer()
	for i := range b.N {
		if _, err := svc.ResolveHostCached(context.Background(), org, hosts[i%len(hosts)]); err != nil {
			b.Fatal(err)
		}
	}
}
