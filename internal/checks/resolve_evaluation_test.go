package checks_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// evaluationFixture is cacheFixture with a local check on web, so the
// evaluation's resolve has every part to get right: org, group and local
// checks, and the groups.
func evaluationFixture(t *testing.T, cached bool) *cacheFixture {
	t.Helper()
	f := newCacheFixture(t, cached)
	local := &fakeLocalChecks{byHost: map[uuid.UUID][]checks.LocalCheck{f.web: {{Key: "local-a", Plugin: checks.PluginCPU, Interval: time.Minute}}}}
	opts := []checks.Option{checks.WithMatcher(f.matcher), checks.WithHostRoster(f.roster), checks.WithClock(func() time.Time { return f.now }), checks.WithLocalChecks(local)}
	if cached {
		opts = append(opts, checks.WithResolveCache(f.gens, time.Minute))
	}
	f.svc = checks.NewService(f.store, opts...)
	return f
}

func (f *cacheFixture) evaluate(t *testing.T, host uuid.UUID) (checks.ResolvedSet, []uuid.UUID) {
	t.Helper()
	rs, groups, err := f.svc.ResolveForEvaluation(ctx, f.org, host)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]uuid.UUID, len(groups))
	for i, g := range groups {
		ids[i] = g.ID
	}
	return rs, ids
}

// TestResolveForEvaluationAgreesWithTheUncachedResolve (backlog 3.32): for
// every kind of host, the evaluation's resolve — cached or not — is
// ResolveHostWithLocal's set (local checks included) and GroupsForHost's
// groups.
func TestResolveForEvaluationAgreesWithTheUncachedResolve(t *testing.T) {
	for _, cached := range []bool{true, false} {
		f := evaluationFixture(t, cached)
		for name, host := range map[string]uuid.UUID{"group member": f.web, "org only": f.db, "unmonitored": f.idle, "unknown": uuid.New()} {
			want, err := f.svc.ResolveHostWithLocal(ctx, f.org, host)
			if err != nil {
				t.Fatal(err)
			}
			wantGroups, err := f.svc.GroupsForHost(ctx, f.org, host)
			if err != nil {
				t.Fatal(err)
			}
			got, groups := f.evaluate(t, host)
			if got.Version != want.Version || got.HostID != want.HostID ||
				!slices.Equal(keysOf(got), keysOf(want)) || !slices.Equal(localKeys(got.Local), localKeys(want.Local)) ||
				len(got.Synthetic) != len(want.Synthetic) {
				t.Fatalf("cached=%v %s: %+v, want %+v", cached, name, got, want)
			}
			wantIDs := make([]uuid.UUID, len(wantGroups))
			for i, g := range wantGroups {
				wantIDs[i] = g.ID
			}
			if !slices.Equal(groups, wantIDs) {
				t.Fatalf("cached=%v %s: groups %v, want %v", cached, name, groups, wantIDs)
			}
		}
	}
}

// TestResolveForEvaluationLoadsOncePerGeneration: a tick's hosts read the
// token each and the organization's inputs once; without the cache each
// host loads them once, not twice (resolve and groups share one load).
func TestResolveForEvaluationLoadsOncePerGeneration(t *testing.T) {
	f := evaluationFixture(t, true)
	for range 10 {
		f.evaluate(t, f.web)
		f.evaluate(t, f.db)
	}
	if f.roster.loads != 1 || f.matcher.calls != 1 || f.gens.calls != 20 {
		t.Fatalf("cached: loads %d, expansions %d, token reads %d over 20 hosts; want 1, 1, 20", f.roster.loads, f.matcher.calls, f.gens.calls)
	}
	u := evaluationFixture(t, false)
	for range 3 {
		u.evaluate(t, u.web)
	}
	if u.roster.loads != 3 || u.matcher.calls != 3 {
		t.Fatalf("uncached: loads %d, expansions %d over 3 hosts; want 3 and 3", u.roster.loads, u.matcher.calls)
	}
}

// TestResolveForEvaluationSeesAWriteAtOnce: a write between two hosts of
// one tick replaces the token, and the next host is resolved against it.
func TestResolveForEvaluationSeesAWriteAtOnce(t *testing.T) {
	f := evaluationFixture(t, true)
	if got, groups := f.evaluate(t, f.db); len(keysOf(got)) != 1 || len(groups) != 0 {
		t.Fatalf("db before: %v in %v, want cpu in no group", keysOf(got), groups)
	}
	f.matcher.bySelector["role=web"] = []uuid.UUID{f.web, f.db}
	f.gens.write(f.org)
	if got, groups := f.evaluate(t, f.db); !slices.Equal(keysOf(got), []string{"cpu", "disk"}) || len(groups) != 1 {
		t.Fatalf("db after its tag moved it into web: %v in %v, want cpu and disk in web", keysOf(got), groups)
	}
}
