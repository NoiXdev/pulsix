package rules_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// fakeGroupHosts answers the conflict port from fixed maps and counts the
// calls: the answer must come from one read (fix round 1, M-1).
type fakeGroupHosts struct {
	members map[uuid.UUID][]uuid.UUID
	ranks   map[uuid.UUID][]rules.GroupRank
	calls   *int
}

func (f fakeGroupHosts) MemberGroupRanks(_ context.Context, _, group uuid.UUID) (map[uuid.UUID][]rules.GroupRank, error) {
	if f.calls != nil {
		*f.calls++
	}
	out := map[uuid.UUID][]rules.GroupRank{}
	for _, h := range f.members[group] {
		out[h] = f.ranks[h]
	}
	return out, nil
}

// TestConflictsListsTiedHosts (plan R18): the hosts where a group rule
// ties on priority with a different rule of another group, and only
// those; a host-scoped rule on a host takes it out of the conflict.
func TestConflictsListsTiedHosts(t *testing.T) {
	store := newFakeStore()
	org := uuid.Must(uuid.NewV7())
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	h1, h2, h3 := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	rankA, rankB := rules.GroupRank{ID: a, CreatedAt: fixedTime(1)}, rules.GroupRank{ID: b, CreatedAt: fixedTime(2)}
	calls := 0
	ports := fakeGroupHosts{
		members: map[uuid.UUID][]uuid.UUID{a: {h1, h2, h3}},
		ranks:   map[uuid.UUID][]rules.GroupRank{h1: {rankA, rankB}, h2: {rankA}, h3: {rankA, rankB}},
		calls:   &calls,
	}
	mk := func(scope rules.Scope, src string) rules.Rule {
		r := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
		r.OrgID, r.Scope, r.Source, r.Trigger = org, scope, src, mustParse(src)
		return r
	}
	ra := mk(rules.ScopeGroup, "cpu.used_pct > 80")
	ra.GroupID = &a
	rb := mk(rules.ScopeGroup, "cpu.used_pct > 90")
	rb.GroupID = &b
	rh := mk(rules.ScopeHost, "cpu.used_pct > 99")
	rh.HostID = &h3
	for _, r := range []rules.Rule{ra, rb, rh} {
		if err := store.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	svc := rules.NewService(store, rules.WithGroupHosts(ports))
	got, err := svc.Conflicts(ctx, org, ra.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].HostID != h1 || len(got[0].With) != 2 || got[0].With[0].ID != ra.ID || got[0].With[1].ID != rb.ID {
		t.Fatalf("conflicts = %+v, want h1 with both rules", got)
	}
	if calls != 1 {
		t.Fatalf("membership read %d times, want once for all hosts", calls)
	}
}

// TestConflictsNonGroupRuleEmpty: a rule that is not group-scoped has no
// conflict; an unknown rule is ErrNotFound.
func TestConflictsNonGroupRuleEmpty(t *testing.T) {
	store := newFakeStore()
	org := uuid.Must(uuid.NewV7())
	r := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
	r.OrgID = org
	if err := store.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	svc := rules.NewService(store, rules.WithGroupHosts(fakeGroupHosts{}))
	if got, err := svc.Conflicts(ctx, org, r.ID); err != nil || len(got) != 0 {
		t.Fatalf("org rule conflicts = %+v, %v", got, err)
	}
	if _, err := svc.Conflicts(ctx, org, uuid.Must(uuid.NewV7())); err == nil {
		t.Fatal("unknown rule: want an error")
	}
}
