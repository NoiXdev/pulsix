package checks_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// treeFixture is one organization with hosts h1..h6 and a matcher the
// cases fill per selector.
type treeFixture struct {
	store   *fakeStore
	matcher *fakeGroupMatcher
	roster  *fakeHostRoster
	org     uuid.UUID
	h       []uuid.UUID
}

func newTreeFixture() *treeFixture {
	store, matcher, roster, org := newResolverFixture()
	f := &treeFixture{store: store, matcher: matcher, roster: roster, org: org}
	for range 6 {
		id := uuid.Must(uuid.NewV7())
		f.h = append(f.h, id)
		roster.monitored[id] = true
	}
	return f
}

func (f *treeFixture) svc(opts ...checks.Option) *checks.Service {
	return checks.NewService(f.store, append([]checks.Option{checks.WithMatcher(f.matcher), checks.WithHostRoster(f.roster)}, opts...)...)
}

// put stores a group under parent (nil: top level) with mode, matching
// hosts by index through its own selector.
func (f *treeFixture) put(name string, parent *checks.Group, mode checks.MembershipMode, hosts ...int) checks.Group {
	g := checks.Group{OrgID: f.org, Name: name, CreatedAt: fixedTime(len(f.store.byID))}
	if len(hosts) > 0 {
		g.Selector = "name=" + name
		for _, i := range hosts {
			f.matcher.bySelector[g.Selector] = append(f.matcher.bySelector[g.Selector], f.h[i])
		}
	}
	if parent != nil {
		g.ParentID, g.Mode = &parent.ID, mode
	}
	return putGroup(f.store, g)
}

func (f *treeFixture) entry(t *testing.T, g checks.Group, host int, mode checks.MemberMode) {
	t.Helper()
	if _, _, err := f.store.SetGroupMember(ctx, checks.GroupMember{OrgID: f.org, GroupID: g.ID, HostID: f.h[host], Mode: mode}); err != nil {
		t.Fatal(err)
	}
}

func (f *treeFixture) members(t *testing.T, g checks.Group) []int {
	t.Helper()
	ids, err := f.svc().GroupMembers(ctx, f.org, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for i, h := range f.h {
		if slices.Contains(ids, h) {
			out = append(out, i)
		}
	}
	return out
}

// TestExpandTreeMembership (spec "Tree and membership", review focus 3):
// direct(G) = (selector ∪ added) [∩ direct(parent) if within_parent] −
// excluded(G) − excluded(ancestors); members(G) = direct(G) ∪ members of
// the children.
func TestExpandTreeMembership(t *testing.T) {
	t.Run("within_parent filters to the parent's direct members", func(t *testing.T) {
		f := newTreeFixture()
		p := f.put("p", nil, "", 0, 1)
		c := f.put("c", &p, checks.ModeWithinParent, 1, 2)
		if got := f.members(t, c); !slices.Equal(got, []int{1}) {
			t.Fatalf("child = %v, want [1]", got)
		}
		if got := f.members(t, p); !slices.Equal(got, []int{0, 1}) {
			t.Fatalf("parent = %v, want [0 1]", got)
		}
	})
	t.Run("independent decides alone and counts for the parent", func(t *testing.T) {
		f := newTreeFixture()
		p := f.put("p", nil, "", 0, 1)
		c := f.put("c", &p, checks.ModeIndependent, 1, 2)
		if got := f.members(t, c); !slices.Equal(got, []int{1, 2}) {
			t.Fatalf("child = %v, want [1 2]", got)
		}
		// Host 2 reaches the parent only through the child.
		if got := f.members(t, p); !slices.Equal(got, []int{0, 1, 2}) {
			t.Fatalf("parent = %v, want [0 1 2]", got)
		}
	})
	t.Run("an ancestor's exclusion removes the host from an independent child", func(t *testing.T) {
		f := newTreeFixture()
		p := f.put("p", nil, "", 0)
		c := f.put("c", &p, checks.ModeIndependent, 1, 2)
		g := f.put("g", &c, checks.ModeIndependent, 2, 3)
		f.entry(t, p, 2, checks.MemberExcluded)
		if got := f.members(t, g); !slices.Equal(got, []int{3}) {
			t.Fatalf("grandchild = %v, want [3]", got)
		}
		if got := f.members(t, p); !slices.Equal(got, []int{0, 1, 3}) {
			t.Fatalf("parent = %v, want [0 1 3]", got)
		}
	})
	t.Run("within_parent reads the parent's direct members, not its other children", func(t *testing.T) {
		f := newTreeFixture()
		p := f.put("p", nil, "", 0)
		f.put("ind", &p, checks.ModeIndependent, 1)
		w := f.put("w", &p, checks.ModeWithinParent, 0, 1)
		if got := f.members(t, w); !slices.Equal(got, []int{0}) {
			t.Fatalf("within child = %v, want [0]", got)
		}
	})
	t.Run("an added host of a within_parent child is filtered too", func(t *testing.T) {
		f := newTreeFixture()
		p := f.put("p", nil, "", 0)
		c := f.put("c", &p, checks.ModeWithinParent)
		f.entry(t, c, 0, checks.MemberAdded)
		f.entry(t, c, 4, checks.MemberAdded)
		if got := f.members(t, c); !slices.Equal(got, []int{0}) {
			t.Fatalf("child = %v, want [0]", got)
		}
	})
	t.Run("a folder parent holds its children's members", func(t *testing.T) {
		f := newTreeFixture()
		folder := f.put("folder", nil, "")
		f.put("a", &folder, checks.ModeIndependent, 0)
		f.put("b", &folder, checks.ModeIndependent, 1)
		f.put("w", &folder, checks.ModeWithinParent, 2)
		if got := f.members(t, folder); !slices.Equal(got, []int{0, 1}) {
			t.Fatalf("folder = %v, want [0 1]", got)
		}
	})
}

// TestGroupsForHostIncludesAncestors: a host in a child is in every
// ancestor, so whatever adds up on a parent (windows, silences, routes)
// reaches it through GroupsForHost.
func TestGroupsForHostIncludesAncestors(t *testing.T) {
	f := newTreeFixture()
	p := f.put("customer-a", nil, "")
	c := f.put("web", &p, checks.ModeIndependent, 0)
	groups, err := f.svc().GroupsForHost(ctx, f.org, f.h[0])
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for _, g := range groups {
		ids = append(ids, g.ID)
	}
	if !slices.Contains(ids, p.ID) || !slices.Contains(ids, c.ID) || len(ids) != 2 {
		t.Fatalf("groups = %v, want the child and its parent", ids)
	}
}

// TestGroupMembersIncludesDescendants: probe vantage groups, the fleet
// filter and status page group components read GroupMembers.
func TestGroupMembersIncludesDescendants(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0)
	c := f.put("c", &p, checks.ModeIndependent, 1)
	f.put("g", &c, checks.ModeIndependent, 2)
	if got := f.members(t, p); !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatalf("members = %v", got)
	}
}

// TestGroupHostsMarksViaAndFiltered (R14): inherited members come via a
// child; an own added host the parent keeps out is listed as filtered.
func TestGroupHostsMarksViaAndFiltered(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0)
	c := f.put("c", &p, checks.ModeIndependent, 1)
	w := f.put("w", &p, checks.ModeWithinParent)
	f.entry(t, w, 3, checks.MemberAdded)
	f.entry(t, w, 0, checks.MemberAdded)
	svc := f.svc()
	got, err := svc.GroupHosts(ctx, f.org, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	byHost := map[uuid.UUID]checks.GroupHost{}
	for _, h := range got {
		byHost[h.HostID] = h
	}
	if h := byHost[f.h[0]]; h.Source != checks.SourceSelector {
		t.Errorf("host 0 = %+v, want selector", h)
	}
	if h := byHost[f.h[1]]; h.Source != checks.SourceChild || h.Via != c.ID {
		t.Errorf("host 1 = %+v, want via c", h)
	}
	if len(got) != 2 {
		t.Errorf("parent lists %+v, want two hosts", got)
	}
	got, err = svc.GroupHosts(ctx, f.org, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	byHost = map[uuid.UUID]checks.GroupHost{}
	for _, h := range got {
		byHost[h.HostID] = h
	}
	if h := byHost[f.h[3]]; h.Source != checks.SourceFiltered {
		t.Errorf("host 3 = %+v, want filtered", h)
	}
	if h := byHost[f.h[0]]; h.Source != checks.SourceAdded {
		t.Errorf("host 0 = %+v, want added", h)
	}
}

// TestPreviewPlacedAppliesParent (R15): the editor's preview of a new
// child applies the parent it is placed under and its mode.
func TestPreviewPlacedAppliesParent(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0, 1)
	f.matcher.bySelector["role=x"] = []uuid.UUID{f.h[1], f.h[2]}
	svc := f.svc()
	got, err := svc.PreviewPlaced(ctx, f.org, checks.PlacedPreview{Selector: "role=x", ParentID: &p.ID, Mode: checks.ModeWithinParent})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].HostID != f.h[1] {
		t.Fatalf("within parent preview = %+v, want host 1", got)
	}
	got, err = svc.PreviewPlaced(ctx, f.org, checks.PlacedPreview{Selector: "role=x", ParentID: &p.ID, Mode: checks.ModeIndependent})
	if err != nil || len(got) != 2 {
		t.Fatalf("independent preview = %+v, %v, want hosts 1 and 2", got, err)
	}
	// A saved group placed under its own child is refused.
	c := f.put("c", &p, checks.ModeIndependent)
	if _, err := svc.PreviewPlaced(ctx, f.org, checks.PlacedPreview{GroupID: &p.ID, Selector: "", ParentID: &c.ID, Mode: checks.ModeIndependent}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Fatalf("cycle preview = %v, want ErrInvalidInput", err)
	}
}

// TestUpdateGroupRefusesBadParent: the service refuses a cycle, a depth
// over five, an unknown parent and a mode without a parent; a parent
// without a mode defaults to within_parent.
func TestUpdateGroupRefusesBadParent(t *testing.T) {
	f := newTreeFixture()
	svc := f.svc()
	prev, err := svc.CreateGroup(ctx, f.org, checks.GroupInput{Name: "l1"})
	if err != nil {
		t.Fatal(err)
	}
	l1 := prev
	for _, name := range []string{"l2", "l3", "l4", "l5"} {
		parent := prev.ID
		g, err := svc.CreateGroup(ctx, f.org, checks.GroupInput{Name: name, ParentID: &parent})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if g.Mode != checks.ModeWithinParent {
			t.Fatalf("%s mode = %q, want within_parent by default", name, g.Mode)
		}
		prev = g
	}
	unknown := uuid.Must(uuid.NewV7())
	for name, in := range map[string]checks.GroupInput{
		"depth six":       {Name: "l6", ParentID: &prev.ID},
		"unknown parent":  {Name: "x", ParentID: &unknown},
		"mode, no parent": {Name: "y", Mode: checks.ModeIndependent},
		"unknown mode":    {Name: "z", ParentID: &l1.ID, Mode: "sideways"},
	} {
		if _, err := svc.CreateGroup(ctx, f.org, in); !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("%s: %v, want ErrInvalidInput", name, err)
		}
	}
	if _, err := svc.UpdateGroup(ctx, f.org, l1.ID, checks.GroupInput{Name: "l1", ParentID: &prev.ID}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("cycle: %v, want ErrInvalidInput", err)
	}
	if _, err := svc.UpdateGroup(ctx, f.org, l1.ID, checks.GroupInput{Name: "l1", ParentID: &l1.ID}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("self: %v, want ErrInvalidInput", err)
	}
	other := newTreeFixture()
	foreign := other.put("foreign", nil, "")
	f.store.byID[foreign.ID] = foreign // another organization's group in the same store
	if _, err := svc.CreateGroup(ctx, f.org, checks.GroupInput{Name: "f", ParentID: &foreign.ID}); !errors.Is(err, checks.ErrInvalidInput) {
		t.Errorf("foreign parent: %v, want ErrInvalidInput", err)
	}
}

// TestPlaceGroups: depth and the ancestors' names, root first.
func TestPlaceGroups(t *testing.T) {
	f := newTreeFixture()
	a := f.put("a", nil, "")
	b := f.put("b", &a, checks.ModeIndependent)
	c := f.put("c", &b, checks.ModeIndependent)
	groups, err := f.svc().ListGroups(ctx, f.org)
	if err != nil {
		t.Fatal(err)
	}
	places := checks.PlaceGroups(groups)
	if p := places[c.ID]; p.Depth != 3 || !slices.Equal(p.Path, []string{"a", "b"}) {
		t.Fatalf("c = %+v", p)
	}
	if p := places[a.ID]; p.Depth != 1 || len(p.Path) != 0 {
		t.Fatalf("a = %+v", p)
	}
}

// TestGroupCounts (R17): members include descendants, direct does not.
func TestGroupCounts(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0)
	f.put("c", &p, checks.ModeIndependent, 1, 2)
	counts, err := f.svc().GroupCounts(ctx, f.org)
	if err != nil {
		t.Fatal(err)
	}
	if c := counts[p.ID]; c.Members != 3 || c.Direct != 1 {
		t.Fatalf("p counts = %+v, want 3 members, 1 direct", c)
	}
}

// TestAffectedHostsForGroupCoversTree (R16): a definition bound to an
// ancestor or a descendant makes a group's write matter, and the hosts
// are the group's members, its descendants' included.
func TestAffectedHostsForGroupCoversTree(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0)
	c := f.put("c", &p, checks.ModeIndependent, 1)
	g := f.put("g", &c, checks.ModeIndependent, 2)
	svc := f.svc()
	if got, err := svc.AffectedHostsForGroup(ctx, f.org, c.ID); err != nil || len(got.Hosts) != 0 {
		t.Fatalf("nothing bound = %+v, %v", got, err)
	}
	pid := p.ID
	putDef(f.store, checks.Definition{OrgID: f.org, Key: "pg", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingGroup, GroupID: &pid})
	got, err := svc.AffectedHostsForGroup(ctx, f.org, c.ID)
	if err != nil || !sameIDs(got.Hosts, []uuid.UUID{f.h[1], f.h[2]}) {
		t.Fatalf("bound ancestor = %+v, %v, want hosts 1 and 2", got, err)
	}
	gid := g.ID
	f.store.defsByID = map[uuid.UUID]checks.Definition{}
	putDef(f.store, checks.Definition{OrgID: f.org, Key: "pg", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: true, BindingKind: checks.BindingGroup, GroupID: &gid})
	got, err = svc.AffectedHostsForGroup(ctx, f.org, p.ID)
	if err != nil || !sameIDs(got.Hosts, []uuid.UUID{f.h[0], f.h[1], f.h[2]}) {
		t.Fatalf("bound descendant = %+v, %v, want hosts 0, 1 and 2", got, err)
	}
}

// TestUpdateGroupKeepsAnOmittedPlace (pre-review ruling 2): an update
// that leaves the parent or the mode out keeps the stored one, so a
// client that knows nothing of nesting never un-nests a group; an
// explicit top level clears both.
func TestUpdateGroupKeepsAnOmittedPlace(t *testing.T) {
	f := newTreeFixture()
	svc := f.svc()
	p, err := svc.CreateGroup(ctx, f.org, checks.GroupInput{Name: "p"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := svc.CreateGroup(ctx, f.org, checks.GroupInput{Name: "q"})
	if err != nil {
		t.Fatal(err)
	}
	pid := p.ID
	c, err := svc.CreateGroup(ctx, f.org, checks.GroupInput{Name: "c", ParentID: &pid, Mode: checks.ModeIndependent})
	if err != nil {
		t.Fatal(err)
	}
	// Both left out: the place stays.
	got, err := svc.UpdateGroup(ctx, f.org, c.ID, checks.GroupInput{Name: "c2", Priority: 3, KeepParent: true, KeepMode: true})
	if err != nil || got.ParentID == nil || *got.ParentID != p.ID || got.Mode != checks.ModeIndependent || got.Name != "c2" {
		t.Fatalf("keep both = %+v, %v", got, err)
	}
	// A new parent with the mode left out keeps the mode.
	qid := q.ID
	got, err = svc.UpdateGroup(ctx, f.org, c.ID, checks.GroupInput{Name: "c2", ParentID: &qid, KeepMode: true})
	if err != nil || got.ParentID == nil || *got.ParentID != q.ID || got.Mode != checks.ModeIndependent {
		t.Fatalf("new parent, kept mode = %+v, %v", got, err)
	}
	// The parent left out with a new mode.
	got, err = svc.UpdateGroup(ctx, f.org, c.ID, checks.GroupInput{Name: "c2", KeepParent: true, Mode: checks.ModeWithinParent})
	if err != nil || *got.ParentID != q.ID || got.Mode != checks.ModeWithinParent {
		t.Fatalf("kept parent, new mode = %+v, %v", got, err)
	}
	// An explicit top level with the mode left out clears the mode.
	got, err = svc.UpdateGroup(ctx, f.org, c.ID, checks.GroupInput{Name: "c2", KeepMode: true})
	if err != nil || got.ParentID != nil || got.Mode != checks.ModeNone {
		t.Fatalf("top level = %+v, %v", got, err)
	}
	// A top-level group given a parent with the mode left out gets the
	// default.
	got, err = svc.UpdateGroup(ctx, f.org, c.ID, checks.GroupInput{Name: "c2", ParentID: &pid, KeepMode: true})
	if err != nil || got.Mode != checks.ModeWithinParent {
		t.Fatalf("new parent from top level = %+v, %v", got, err)
	}
}

// TestPreviewPlacedKeepsAnOmittedPlace (fix round 1, M-3): a saved group's
// preview that leaves the parent and the mode out uses the saved ones, as
// an update does; an explicit top level previews it unfiltered.
func TestPreviewPlacedKeepsAnOmittedPlace(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0)
	c := f.put("c", &p, checks.ModeWithinParent, 0, 1)
	svc := f.svc()
	got, err := svc.PreviewPlaced(ctx, f.org, checks.PlacedPreview{GroupID: &c.ID, Selector: "name=c", KeepParent: true, KeepMode: true})
	if err != nil || len(got) != 1 || got[0].HostID != f.h[0] {
		t.Fatalf("kept place = %+v, %v, want host 0 only", got, err)
	}
	got, err = svc.PreviewPlaced(ctx, f.org, checks.PlacedPreview{GroupID: &c.ID, Selector: "name=c", KeepMode: true})
	if err != nil || len(got) != 2 {
		t.Fatalf("top level = %+v, %v, want hosts 0 and 1", got, err)
	}
}

// TestGroupMembershipReadsTheCachedBundle (fix round 1, M-2): with the
// resolve cache, GroupMembers, GroupHosts and MemberGroups answer from the
// cached bundle — each group's selector is expanded once per generation,
// not again per call (the probe runner asks per vantage group per tick).
func TestGroupMembershipReadsTheCachedBundle(t *testing.T) {
	f := newTreeFixture()
	p := f.put("p", nil, "", 0)
	c := f.put("c", &p, checks.ModeIndependent, 1)
	f.put("other", nil, "", 2)
	gens := &fakeGenerations{gen: map[uuid.UUID]uuid.UUID{f.org: uuid.Must(uuid.NewV7())}}
	svc := f.svc(checks.WithResolveCache(gens, time.Minute))
	for range 3 {
		if got, err := svc.GroupMembers(ctx, f.org, p.ID); err != nil || len(got) != 2 {
			t.Fatalf("members = %v, %v", got, err)
		}
		hosts, err := svc.GroupHosts(ctx, f.org, p.ID)
		if err != nil || len(hosts) != 2 {
			t.Fatalf("hosts = %+v, %v", hosts, err)
		}
		byHost, err := svc.MemberGroups(ctx, f.org, p.ID)
		if err != nil || len(byHost) != 2 || len(byHost[f.h[1]]) != 2 {
			t.Fatalf("member groups = %+v, %v, want hosts 0 and 1, host 1 in p and c", byHost, err)
		}
	}
	if want := 3; f.matcher.calls != want {
		t.Fatalf("selector expansions = %d, want %d (one per group, once)", f.matcher.calls, want)
	}
	if _, err := svc.GroupMembers(ctx, f.org, uuid.Must(uuid.NewV7())); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("unknown group = %v, want ErrNotFound", err)
	}
	_ = c
}

// TestGroupPathsAndChildren (fix round 1, M-8): the tree walks the
// handlers used to do themselves — a group's full path, its children —
// are the service's.
func TestGroupPathsAndChildren(t *testing.T) {
	f := newTreeFixture()
	a := f.put("a", nil, "")
	b := f.put("b", &a, checks.ModeIndependent)
	c := f.put("c", &a, checks.ModeIndependent)
	svc := f.svc()
	paths, err := svc.GroupPaths(ctx, f.org)
	if err != nil || !slices.Equal(paths[b.ID], []string{"a", "b"}) || !slices.Equal(paths[a.ID], []string{"a"}) {
		t.Fatalf("paths = %v, %v", paths, err)
	}
	kids, err := svc.ChildGroups(ctx, f.org, a.ID)
	if err != nil || !sameIDs(kids, []uuid.UUID{b.ID, c.ID}) {
		t.Fatalf("children = %v, %v", kids, err)
	}
}

// TestAffectedJoin: both answers' hosts once each; the whole organization
// absorbs any list.
func TestAffectedJoin(t *testing.T) {
	x, y := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	got := checks.Affected{Hosts: []uuid.UUID{x}}.Join(checks.Affected{Hosts: []uuid.UUID{x, y}})
	if !sameIDs(got.Hosts, []uuid.UUID{x, y}) || got.WholeOrg {
		t.Fatalf("join = %+v", got)
	}
	if got := (checks.Affected{Hosts: []uuid.UUID{x}}).Join(checks.Affected{WholeOrg: true}); !got.WholeOrg || len(got.Hosts) != 0 {
		t.Fatalf("join with whole org = %+v", got)
	}
}
