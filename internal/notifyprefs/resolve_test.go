package notifyprefs

import (
	"bytes"
	"math/rand/v2"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/tenancy"
)

var (
	alice = uuid.MustParse("00000000-0000-4000-8000-0000000000a1")
	bob   = uuid.MustParse("00000000-0000-4000-8000-0000000000b0")
	orgA  = uuid.MustParse("00000000-0000-4000-8000-00000000a000")
	orgB  = uuid.MustParse("00000000-0000-4000-8000-00000000b000")
	grpLo = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	grpHi = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	grpH2 = uuid.MustParse("00000000-0000-4000-8000-000000000003")
)

func TestEffective(t *testing.T) {
	crit := Cell{EventAlertCritical, KindInApp}
	warn := Cell{EventAlertWarning, KindInApp}
	mail := Cell{EventAlertCritical, KindEmail}
	runs := Cell{EventRunFailed, KindInApp}
	both := []GroupRef{{ID: grpLo, Priority: 1}, {ID: grpHi, Priority: 5}}
	tied := []GroupRef{{ID: grpHi, Priority: 5}, {ID: grpH2, Priority: 5}}
	tests := []struct {
		name       string
		rules      []Rule
		user, org  uuid.UUID
		groups     []GroupRef
		cell       Cell
		want       bool
		wantSource Source
	}{
		{"built-in default without any row", nil, alice, orgA, nil, crit, true, Source{Layer: LayerInstallation}},
		{"built-in e-mail is off", nil, alice, orgA, nil, mail, false, Source{Layer: LayerInstallation}},
		{"installation row beats the built-in default",
			[]Rule{{Layer: LayerInstallation, Cell: runs, Enabled: true}}, alice, orgA, nil, runs, true, Source{Layer: LayerInstallation}},
		{"org default beats the installation",
			[]Rule{{Layer: LayerInstallation, Cell: crit, Enabled: true}, {Layer: LayerOrg, OrgID: orgA, Cell: crit}},
			alice, orgA, nil, crit, false, Source{Layer: LayerOrg}},
		{"another org's default is not asked",
			[]Rule{{Layer: LayerOrg, OrgID: orgB, Cell: crit}}, alice, orgA, nil, crit, true, Source{Layer: LayerInstallation}},
		{"person beats the org default",
			[]Rule{{Layer: LayerOrg, OrgID: orgA, Cell: warn, Enabled: true}, {Layer: LayerUser, UserID: alice, Cell: warn}},
			alice, orgA, nil, warn, false, Source{Layer: LayerUser}},
		{"another person's row is not asked",
			[]Rule{{Layer: LayerUser, UserID: bob, Cell: crit}}, alice, orgA, nil, crit, true, Source{Layer: LayerInstallation}},
		{"person×org beats the person",
			[]Rule{{Layer: LayerUser, UserID: alice, Cell: warn}, {Layer: LayerUserOrg, UserID: alice, OrgID: orgA, Cell: warn, Enabled: true}},
			alice, orgA, nil, warn, true, Source{Layer: LayerUserOrg}},
		{"the all-organizations view skips the org layers",
			[]Rule{{Layer: LayerOrg, OrgID: orgA, Cell: crit}, {Layer: LayerUserOrg, UserID: alice, OrgID: orgA, Cell: crit}},
			alice, uuid.Nil, nil, crit, true, Source{Layer: LayerInstallation}},
		{"person×group beats person×org",
			[]Rule{{Layer: LayerUserOrg, UserID: alice, OrgID: orgA, Cell: crit}, {Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpLo, Cell: crit, Enabled: true}},
			alice, orgA, both, crit, true, Source{Layer: LayerUserGroup, GroupID: grpLo}},
		{"the higher-priority group wins",
			[]Rule{{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpLo, Cell: crit, Enabled: true},
				{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpHi, Cell: crit}},
			alice, orgA, both, crit, false, Source{Layer: LayerUserGroup, GroupID: grpHi}},
		{"a tie at the top priority goes to notify",
			[]Rule{{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpHi, Cell: crit},
				{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpH2, Cell: crit, Enabled: true}},
			alice, orgA, tied, crit, true, Source{Layer: LayerUserGroup, GroupID: grpH2}},
		{"a group the person said nothing about is silent",
			[]Rule{{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpLo, Cell: crit}, {Layer: LayerUserOrg, UserID: alice, OrgID: orgA, Cell: crit, Enabled: true}},
			alice, orgA, []GroupRef{{ID: grpHi, Priority: 5}}, crit, true, Source{Layer: LayerUserOrg}},
		{"a group cell of the wrong event is silent",
			[]Rule{{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpHi, Cell: warn, Enabled: true}},
			alice, orgA, both, crit, true, Source{Layer: LayerInstallation}},
		{"another person's group cell is silent",
			[]Rule{{Layer: LayerUserGroup, UserID: bob, OrgID: orgA, GroupID: grpHi, Cell: crit}},
			alice, orgA, both, crit, true, Source{Layer: LayerInstallation}},
		{"groups do not apply to non-alert rows",
			[]Rule{{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpHi, Cell: Cell{EventRunFailed, KindPush}, Enabled: true}},
			alice, orgA, both, Cell{EventRunFailed, KindPush}, false, Source{Layer: LayerInstallation}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, src := NewPrefs(tt.rules).Effective(tt.user, tt.org, tt.groups, tt.cell)
			if got != tt.want || src != tt.wantSource {
				t.Fatalf("Effective = %v from %+v, want %v from %+v", got, src, tt.want, tt.wantSource)
			}
		})
	}
}

func TestStored(t *testing.T) {
	c := Cell{EventAlertWarning, KindInApp}
	p := NewPrefs([]Rule{{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: grpHi, Cell: c, Enabled: true}})
	if v, set := p.Stored(LayerUserGroup, alice, orgA, grpHi, c); !v || !set {
		t.Fatalf("stored = %v, %v", v, set)
	}
	if _, set := p.Stored(LayerUserGroup, alice, orgA, grpLo, c); set {
		t.Fatal("another group reads as set")
	}
	if _, set := p.Stored(LayerUser, alice, uuid.Nil, uuid.Nil, c); set {
		t.Fatal("the person layer reads as set")
	}
}

func TestDefaultsAreTheSpecs(t *testing.T) {
	for _, e := range Events() {
		for _, k := range Kinds() {
			want := k != KindEmail && (e == EventRunRequestWaiting || e == EventDeviceWaiting || e == EventAlertCritical) || (e == EventRunFailed && k == KindInApp)
			if got := Default(Cell{e, k}); got != want {
				t.Errorf("Default(%s, %s) = %v, want %v", e, k, got, want)
			}
		}
	}
}

func TestAllowed(t *testing.T) {
	tests := []struct {
		e      Event
		role   tenancy.Role
		extras []tenancy.Permission
		want   bool
	}{
		{EventRunRequestWaiting, tenancy.RoleOperator, nil, true},
		{EventRunRequestWaiting, tenancy.RoleViewer, nil, false},
		{EventDeviceWaiting, tenancy.RoleViewer, nil, false},
		{EventDeviceWaiting, tenancy.RoleViewer, []tenancy.Permission{tenancy.PermDevicesApprove}, true},
		{EventRunRequestWaiting, tenancy.RoleViewer, []tenancy.Permission{tenancy.PermJobsRun}, false},
		{EventAlertCritical, tenancy.RoleViewer, nil, true},
		{EventRunFailed, tenancy.RoleViewer, nil, true},
		{EventAlertResolved, tenancy.Role("bogus"), nil, false},
	}
	for _, tt := range tests {
		if got := Allowed(tt.e, tt.role, tt.extras); got != tt.want {
			t.Errorf("Allowed(%s, %s, %v) = %v, want %v", tt.e, tt.role, tt.extras, got, tt.want)
		}
	}
}

// TestEffectiveDescendantBeatsAncestor (backlog 4.1b, plan R12): among
// the groups that set a cell, a descendant's value beats its ancestor's,
// whatever the priorities; unrelated groups still decide by priority,
// ties going to notify.
func TestEffectiveDescendantBeatsAncestor(t *testing.T) {
	crit := Cell{EventAlertCritical, KindInApp}
	parent, child, other := grpHi, grpLo, grpH2
	groups := []GroupRef{{ID: parent, Priority: 10}, {ID: child, Priority: 0, ParentID: parent}, {ID: other, Priority: 5}}
	rules := []Rule{
		{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: parent, Cell: crit, Enabled: true},
		{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: child, Cell: crit},
	}
	got, src := NewPrefs(rules).Effective(alice, orgA, groups, crit)
	if got || src.GroupID != child {
		t.Fatalf("Effective = %v from %+v, want off from the child", got, src)
	}
	// The spec's non-transitive shape: the child (priority 0) beats its
	// parent (10), and the unrelated group (5) beats the child.
	rules = append(rules, Rule{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: other, Cell: crit, Enabled: true})
	got, src = NewPrefs(rules).Effective(alice, orgA, groups, crit)
	if !got || src.GroupID != other {
		t.Fatalf("Effective = %v from %+v, want on from the unrelated group", got, src)
	}
}

// legacyGroup is the person×group decision as it was before backlog 4.1b:
// the top priority among the groups that set the cell, ties going to on,
// the smallest id among the top-priority groups holding the value.
func legacyGroup(rules []Rule, user, org uuid.UUID, groups []GroupRef, c Cell) (bool, uuid.UUID, bool) {
	set := map[uuid.UUID]bool{}
	for _, r := range rules {
		if r.Layer == LayerUserGroup && r.UserID == user && r.OrgID == org && r.Cell == c {
			set[r.GroupID] = r.Enabled
		}
	}
	found, best := false, 0
	for _, g := range groups {
		if _, ok := set[g.ID]; ok && (!found || g.Priority > best) {
			found, best = true, g.Priority
		}
	}
	if !found {
		return false, uuid.Nil, false
	}
	value := false
	for _, g := range groups {
		if v, ok := set[g.ID]; ok && g.Priority == best && v {
			value = true
		}
	}
	var winner uuid.UUID
	for _, g := range groups {
		if v, ok := set[g.ID]; ok && g.Priority == best && v == value && (winner == uuid.Nil || bytes.Compare(g.ID[:], winner[:]) < 0) {
			winner = g.ID
		}
	}
	return value, winner, true
}

// TestEffectiveFlatGroupsUnchanged (golden, fix round 1 M-9): without a
// parent anywhere the person×group layer decides exactly as before nesting,
// over random priorities, values and memberships.
func TestEffectiveFlatGroupsUnchanged(t *testing.T) {
	crit := Cell{EventAlertCritical, KindInApp}
	r := rand.New(rand.NewPCG(9, 4))
	for round := range 500 {
		var groups []GroupRef
		var rules []Rule
		for range 1 + r.IntN(5) {
			g := GroupRef{ID: uuid.New(), Priority: r.IntN(3)}
			groups = append(groups, g)
			if r.IntN(3) > 0 {
				rules = append(rules, Rule{Layer: LayerUserGroup, UserID: alice, OrgID: orgA, GroupID: g.ID, Cell: crit, Enabled: r.IntN(2) == 0})
			}
		}
		got, src := NewPrefs(rules).Effective(alice, orgA, groups, crit)
		want, winner, ok := legacyGroup(rules, alice, orgA, groups, crit)
		if !ok {
			if src.Layer == LayerUserGroup {
				t.Fatalf("round %d: group layer decided, want none", round)
			}
			continue
		}
		if got != want || src != (Source{Layer: LayerUserGroup, GroupID: winner}) {
			t.Fatalf("round %d: got %v from %+v, want %v from %s", round, got, src, want, winner)
		}
	}
}
