package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// cachedChecksService is the checks service as Build wires it for agent
// heartbeats, over d, with a max age long enough that only the resolve
// generation can explain a reload.
func cachedChecksService(d *db.DB) *checks.Service {
	hostsSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	store := checks.NewSQLStore(d)
	return checks.NewService(store,
		checks.WithMatcher(NewChecksHostMatcher(hostsSvc)),
		checks.WithHostRoster(NewChecksHostRoster(hostsSvc)),
		checks.WithResolveCache(store, time.Hour))
}

// TestResolveHostCachedSeesWritesThroughAnotherManager (backlog 3.19): one
// manager answers heartbeats from its cache; definitions, groups and tags
// written through a second manager's connection reach its very next
// answer, which always equals an uncached resolve.
func TestResolveHostCachedSeesWritesThroughAnotherManager(t *testing.T) {
	ctx := context.Background()
	a, b := testdb.Open(t), testdb.Open(t)
	q := gen.New(b.Pool())
	org, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "cache", Name: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := q.CreateHost(ctx, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "web-1", Facts: []byte(`{}`), Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: host.ID, OrgID: org.ID, Key: "role", Value: "web", Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	cached := cachedChecksService(a)
	scopedB := db.WithOrgScope(ctx, org.ID)
	storeB := checks.NewSQLStore(b)

	keys := func() []string {
		t.Helper()
		got, err := cached.ResolveHostCached(ctx, org.ID, host.ID)
		if err != nil {
			t.Fatal(err)
		}
		want, err := cached.ResolveHost(ctx, org.ID, host.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Version != want.Version {
			t.Fatalf("cached version %s, uncached %s", got.Version, want.Version)
		}
		out := make([]string, len(got.Checks))
		for i, c := range got.Checks {
			out[i] = c.Key
		}
		return out
	}
	def := func(key string, kind checks.BindingKind, group *uuid.UUID) checks.Definition {
		return checks.Definition{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Key: key, Plugin: checks.PluginCPU,
			Interval: time.Minute, Enabled: true, Origin: "custom", BindingKind: kind, GroupID: group}
	}

	if got := keys(); len(got) != 0 {
		t.Fatalf("before any definition: %v", got)
	}
	if _, err := storeB.CreateDefinition(scopedB, def("cpu", checks.BindingOrg, nil)); err != nil {
		t.Fatal(err)
	}
	if got := keys(); !slices.Equal(got, []string{"cpu"}) {
		t.Fatalf("after a definition through the other manager: %v, want [cpu]", got)
	}
	g, err := storeB.Create(scopedB, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Name: "db", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.CreateDefinition(scopedB, def("cpu-db", checks.BindingGroup, &g.ID)); err != nil {
		t.Fatal(err)
	}
	if got := keys(); !slices.Equal(got, []string{"cpu"}) {
		t.Fatalf("a group the host is not in: %v, want [cpu]", got)
	}
	if err := q.DeleteManualHostTags(ctx, gen.DeleteManualHostTagsParams{OrgID: org.ID, HostID: host.ID}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: host.ID, OrgID: org.ID, Key: "role", Value: "db", Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	if got := keys(); !slices.Equal(got, []string{"cpu", "cpu-db"}) {
		t.Fatalf("after the host's tag moved it into the group: %v, want [cpu cpu-db]", got)
	}
	monitored := false
	if _, err := q.PatchHostCapabilities(ctx, gen.PatchHostCapabilitiesParams{ID: host.ID, OrgID: org.ID, Monitored: &monitored}); err != nil {
		t.Fatal(err)
	}
	if got := keys(); len(got) != 0 {
		t.Fatalf("after the host was unmonitored: %v, want nothing", got)
	}
}
