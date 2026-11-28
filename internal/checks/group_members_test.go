package checks_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// membersFixture is one organization with a group whose selector matches
// a and b; b is excluded, c is added. d matches nothing and has no entry.
type membersFixture struct {
	store      *fakeStore
	matcher    *fakeGroupMatcher
	roster     *fakeHostRoster
	org        uuid.UUID
	group      checks.Group
	a, b, c, d uuid.UUID
}

func newMembersFixture(t *testing.T) *membersFixture {
	t.Helper()
	store, matcher, roster, org := newResolverFixture()
	f := &membersFixture{store: store, matcher: matcher, roster: roster, org: org}
	f.a, f.b, f.c, f.d = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	f.group = putGroup(store, checks.Group{OrgID: org, Name: "db", Selector: "role=db", Priority: 1, CreatedAt: fixedTime(1)})
	matcher.bySelector["role=db"] = []uuid.UUID{f.a, f.b}
	for _, h := range []uuid.UUID{f.a, f.b, f.c, f.d} {
		roster.monitored[h] = true
	}
	f.set(t, f.b, checks.MemberExcluded)
	f.set(t, f.c, checks.MemberAdded)
	return f
}

func (f *membersFixture) set(t *testing.T, host uuid.UUID, mode checks.MemberMode) {
	t.Helper()
	if _, _, err := f.store.SetGroupMember(ctx, checks.GroupMember{OrgID: f.org, GroupID: f.group.ID, HostID: host, Mode: mode}); err != nil {
		t.Fatal(err)
	}
}

func (f *membersFixture) svc(opts ...checks.Option) *checks.Service {
	return checks.NewService(f.store, append([]checks.Option{checks.WithMatcher(f.matcher), checks.WithHostRoster(f.roster)}, opts...)...)
}

func sortedIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	return out
}

// TestGroupsForHostAppliesMembers (backlog 4.1): a group's hosts are the
// selector's matches, plus the added hosts, minus the excluded ones — the
// membership alert routing and muting read.
func TestGroupsForHostAppliesMembers(t *testing.T) {
	f := newMembersFixture(t)
	svc := f.svc()
	for host, want := range map[uuid.UUID]bool{f.a: true, f.b: false, f.c: true, f.d: false} {
		groups, err := svc.GroupsForHost(ctx, f.org, host)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(groups) == 1 && groups[0].ID == f.group.ID; got != want {
			t.Fatalf("host %s in group = %v, want %v", host, got, want)
		}
	}
}

// TestGroupMembersAppliesMembers: the one-group answer probe vantages and
// the fleet filter read agrees with GroupsForHost; a missing group is
// ErrNotFound.
func TestGroupMembersAppliesMembers(t *testing.T) {
	f := newMembersFixture(t)
	svc := f.svc()
	got, err := svc.GroupMembers(ctx, f.org, f.group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := sortedIDs([]uuid.UUID{f.a, f.c}); !slices.Equal(sortedIDs(got), want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
	if _, err := svc.GroupMembers(ctx, f.org, uuid.Must(uuid.NewV7())); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("unknown group = %v, want ErrNotFound", err)
	}
	if _, err := svc.GroupMembers(ctx, uuid.Must(uuid.NewV7()), f.group.ID); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("another organization's group = %v, want ErrNotFound", err)
	}
}

// TestResolveAppliesGroupMembers: a check bound to the group reaches the
// added host and not the excluded one, through ResolveHost, the cached
// resolve and the rule evaluation's resolve alike.
func TestResolveAppliesGroupMembers(t *testing.T) {
	f := newMembersFixture(t)
	gid := f.group.ID
	putDef(f.store, checks.Definition{OrgID: f.org, Key: "pg", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingGroup, GroupID: &gid})
	gens := &fakeGenerations{gen: map[uuid.UUID]uuid.UUID{f.org: uuid.Must(uuid.NewV7())}}
	svc := f.svc(checks.WithResolveCache(gens, time.Minute))
	for host, want := range map[uuid.UUID]int{f.a: 1, f.b: 0, f.c: 1, f.d: 0} {
		rs, err := svc.ResolveHost(ctx, f.org, host)
		if err != nil {
			t.Fatal(err)
		}
		cached, err := svc.ResolveHostCached(ctx, f.org, host)
		if err != nil {
			t.Fatal(err)
		}
		evaluated, groups, err := svc.ResolveForEvaluation(ctx, f.org, host)
		if err != nil {
			t.Fatal(err)
		}
		if len(rs.Checks) != want || len(cached.Checks) != want || len(evaluated.Checks) != want || len(groups) != want {
			t.Fatalf("host %s: checks %d/%d/%d, groups %d, want %d each", host, len(rs.Checks), len(cached.Checks), len(evaluated.Checks), len(groups), want)
		}
	}
}

// TestManualOnlyGroup (R2): an empty selector is accepted, matches no
// host, needs no matcher, and the added hosts are the group.
func TestManualOnlyGroup(t *testing.T) {
	store, _, roster, org := newResolverFixture()
	svc := checks.NewService(store, checks.WithHostRoster(roster))
	g, err := svc.CreateGroup(ctx, org, checks.GroupInput{Name: "pets", Selector: "   "})
	if err != nil {
		t.Fatal(err)
	}
	if g.Selector != "" {
		t.Fatalf("selector = %q, want empty", g.Selector)
	}
	host := uuid.Must(uuid.NewV7())
	if _, _, err := svc.SetGroupMember(ctx, org, g.ID, host, checks.MemberAdded); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GroupMembers(ctx, org, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []uuid.UUID{host}) {
		t.Fatalf("members = %v, want only the added host", got)
	}
	groups, err := svc.GroupsForHost(ctx, org, host)
	if err != nil || len(groups) != 1 {
		t.Fatalf("GroupsForHost = %v, %v", groups, err)
	}
	if ids, err := svc.Preview(ctx, org, ""); err != nil || len(ids) != 0 {
		t.Fatalf("Preview(\"\") = %v, %v, want no host and no error", ids, err)
	}
}

// TestGroupHostsReportsSources: the members list marks each host by why it
// is listed; an excluded host the selector no longer matches stays listed
// (its entry still exists), and the count of members leaves excluded out.
func TestGroupHostsReportsSources(t *testing.T) {
	f := newMembersFixture(t)
	f.set(t, f.d, checks.MemberExcluded) // matched by nothing
	got, err := f.svc().GroupHosts(ctx, f.org, f.group.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]checks.MemberSource{f.a: checks.SourceSelector, f.b: checks.SourceExcluded, f.c: checks.SourceAdded, f.d: checks.SourceExcluded}
	if len(got) != len(want) {
		t.Fatalf("hosts = %+v, want %d", got, len(want))
	}
	for _, h := range got {
		if want[h.HostID] != h.Source {
			t.Fatalf("host %s source = %q, want %q", h.HostID, h.Source, want[h.HostID])
		}
	}
}

// TestPreviewGroupAppliesMembers: the editor's preview of a typed selector
// for a saved group applies that group's entries; an unknown group is
// ErrNotFound and an unparseable selector ErrInvalidInput.
func TestPreviewGroupAppliesMembers(t *testing.T) {
	f := newMembersFixture(t)
	f.matcher.bySelector["role in (db, x)"] = []uuid.UUID{f.a, f.b, f.d}
	svc := f.svc()
	got, err := svc.PreviewGroup(ctx, f.org, f.group.ID, "role in (db, x)")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[uuid.UUID]checks.MemberSource{}
	for _, h := range got {
		sources[h.HostID] = h.Source
	}
	want := map[uuid.UUID]checks.MemberSource{f.a: checks.SourceSelector, f.b: checks.SourceExcluded, f.c: checks.SourceAdded, f.d: checks.SourceSelector}
	if len(sources) != len(want) {
		t.Fatalf("preview = %+v", got)
	}
	for id, s := range want {
		if sources[id] != s {
			t.Fatalf("host %s = %q, want %q", id, sources[id], s)
		}
	}
	if _, err := svc.PreviewGroup(ctx, f.org, uuid.Must(uuid.NewV7()), "role=db"); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("unknown group = %v, want ErrNotFound", err)
	}
	if _, err := svc.PreviewGroup(ctx, f.org, f.group.ID, "role="); !errors.Is(err, checks.ErrInvalidInput) {
		t.Fatalf("bad selector = %v, want ErrInvalidInput", err)
	}
	empty, err := svc.PreviewGroup(ctx, f.org, f.group.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range empty {
		if h.HostID == f.c && h.Source != checks.SourceAdded {
			t.Fatalf("empty selector: %+v", empty)
		}
		if h.Source == checks.SourceSelector {
			t.Fatalf("empty selector matched %s", h.HostID)
		}
	}
}

// TestSetGroupMemberValidates: an unknown mode is ErrInvalidInput, a
// missing group ErrNotFound; RemoveGroupMember of a host without an entry
// is ErrNotFound.
func TestSetGroupMemberValidates(t *testing.T) {
	f := newMembersFixture(t)
	svc := f.svc()
	if _, _, err := svc.SetGroupMember(ctx, f.org, f.group.ID, f.d, checks.MemberMode("both")); !errors.Is(err, checks.ErrInvalidInput) {
		t.Fatalf("bad mode = %v, want ErrInvalidInput", err)
	}
	if _, _, err := svc.SetGroupMember(ctx, f.org, uuid.Must(uuid.NewV7()), f.d, checks.MemberAdded); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("unknown group = %v, want ErrNotFound", err)
	}
	if err := svc.RemoveGroupMember(ctx, f.org, f.group.ID, f.d); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("remove without entry = %v, want ErrNotFound", err)
	}
	if err := svc.RemoveGroupMember(ctx, f.org, f.group.ID, f.b); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GroupMembers(ctx, f.org, f.group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, f.b) {
		t.Fatalf("members = %v: removing b's exclusion hands it back to the selector", got)
	}
}

// TestAffectedHostsForGroupHost (R10): an entry change pushes the host when
// a definition binds to the group, nothing otherwise; a group write pushes
// its added hosts too.
func TestAffectedHostsForGroupHost(t *testing.T) {
	f := newMembersFixture(t)
	svc := f.svc()
	if got, err := svc.AffectedHostsForGroupHost(ctx, f.org, f.group.ID, f.d); err != nil || got.WholeOrg || len(got.Hosts) != 0 {
		t.Fatalf("unbound = %+v, %v, want nothing", got, err)
	}
	gid := f.group.ID
	putDef(f.store, checks.Definition{OrgID: f.org, Key: "pg", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingGroup, GroupID: &gid})
	got, err := svc.AffectedHostsForGroupHost(ctx, f.org, f.group.ID, f.d)
	if err != nil || !slices.Equal(got.Hosts, []uuid.UUID{f.d}) {
		t.Fatalf("bound = %+v, %v, want the host", got, err)
	}
	group, err := svc.AffectedHostsForGroup(ctx, f.org, f.group.ID, "role=db")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(group.Hosts, f.c) {
		t.Fatalf("group write affected = %v, want the added host c too", group.Hosts)
	}
}
