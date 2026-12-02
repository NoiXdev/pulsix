package checks_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/grouptree/grouptreetest"
)

// TestWinningDefinitionsSharedCases runs the shared precedence table
// (plan R1) through the check definition resolver: one host in every
// group of the case, one definition per entry under one key.
func TestWinningDefinitionsSharedCases(t *testing.T) {
	for _, c := range grouptreetest.Cases {
		if c.HasVantage() {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			store, matcher, roster, org := newResolverFixture()
			host := uuid.Must(uuid.NewV7())
			roster.monitored[host] = true
			ids, created := c.IDs()
			names := map[uuid.UUID]string{}
			for _, g := range c.Groups {
				grp := checks.Group{ID: ids[g.Name], OrgID: org, Name: g.Name, Priority: g.Priority, CreatedAt: created[g.Name], Selector: "all"}
				if g.Parent != "" {
					p := ids[g.Parent]
					grp.ParentID, grp.Mode = &p, checks.ModeIndependent
				}
				putGroup(store, grp)
				names[grp.ID] = g.Name
			}
			matcher.bySelector["all"] = []uuid.UUID{host}
			if c.Org != "" {
				putDef(store, checks.Definition{OrgID: org, Key: "cpu", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: true,
					Params: map[string]any{"v": c.Org}, BindingKind: checks.BindingOrg})
			}
			for _, e := range c.Entries {
				gid := ids[e.Group]
				putDef(store, checks.Definition{OrgID: org, Key: "cpu", Plugin: checks.PluginCPU, Interval: time.Minute, Enabled: !e.Off,
					Params: map[string]any{"v": e.Value}, BindingKind: checks.BindingGroup, GroupID: &gid})
			}
			svc := checks.NewService(store, checks.WithMatcher(matcher), checks.WithHostRoster(roster))
			eff, err := svc.EffectiveHostDetail(ctx, org, host)
			if err != nil {
				t.Fatal(err)
			}
			if len(eff) != 1 {
				t.Fatalf("effective = %+v, want one key", eff)
			}
			groupsOf := func(defs []checks.Definition) []string {
				var out []string
				for _, d := range defs {
					out = append(out, names[*d.GroupID])
				}
				return out
			}
			want := c.ForChecks()
			got := grouptreetest.Outcome{Overridden: groupsOf(eff[0].Overrides), Conflict: groupsOf(eff[0].Conflict)}
			if eff[0].BindingKind == checks.BindingOrg {
				got.Winner = grouptreetest.OrgWinner
			} else {
				got.Winner = names[*eff[0].GroupID]
			}
			if got.Winner != want.Winner || !slices.Equal(got.Overridden, want.Overridden) || !slices.Equal(got.Conflict, want.Conflict) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			// A disabled winner drops the key from what the agent runs.
			rs, err := svc.ResolveHost(ctx, org, host)
			if err != nil {
				t.Fatal(err)
			}
			if wantRun := eff[0].Enabled; (len(rs.Checks) == 1) != wantRun {
				t.Fatalf("runs %d checks, winner enabled %v", len(rs.Checks), wantRun)
			}
		})
	}
}

// legacyWinner is the flat resolver as it was before backlog 4.1b: among
// the host's groups the higher priority, then the older group, then the
// smaller id wins.
func legacyWinner(groups []checks.Group, defs map[uuid.UUID]checks.Definition) checks.Definition {
	var best *checks.Group
	for i := range groups {
		g := &groups[i]
		if _, ok := defs[g.ID]; !ok {
			continue
		}
		if best == nil || g.Priority > best.Priority ||
			(g.Priority == best.Priority && (g.CreatedAt.Before(best.CreatedAt) ||
				(g.CreatedAt.Equal(best.CreatedAt) && bytes.Compare(g.ID[:], best.ID[:]) < 0))) {
			best = g
		}
	}
	return defs[best.ID]
}

// TestWinningDefinitionsMatchLegacyOnFlatGroups (golden, review focus 2):
// without a parent anywhere the resolver picks exactly the definition the
// flat resolver picked, over random priorities, ages, enabled flags and
// memberships.
func TestWinningDefinitionsMatchLegacyOnFlatGroups(t *testing.T) {
	r := rand.New(rand.NewPCG(4, 1))
	for round := range 200 {
		store, matcher, roster, org := newResolverFixture()
		host := uuid.Must(uuid.NewV7())
		roster.monitored[host] = true
		matcher.bySelector["in"] = []uuid.UUID{host}
		var groups []checks.Group
		defs := map[uuid.UUID]checks.Definition{}
		for i := range 2 + r.IntN(5) {
			sel := "in"
			if r.IntN(4) == 0 {
				sel = "out"
			}
			g := putGroup(store, checks.Group{OrgID: org, Name: fmt.Sprint(i), Selector: sel, Priority: r.IntN(3), CreatedAt: fixedTime(r.IntN(2))})
			if sel == "in" {
				groups = append(groups, g)
			}
			gid := g.ID
			d := putDef(store, checks.Definition{OrgID: org, Key: "cpu", Plugin: checks.PluginCPU, Interval: time.Duration(1+r.IntN(3)) * time.Minute,
				Enabled: r.IntN(3) > 0, BindingKind: checks.BindingGroup, GroupID: &gid})
			if sel == "in" {
				defs[gid] = d
			}
		}
		if len(groups) == 0 {
			continue
		}
		svc := checks.NewService(store, checks.WithMatcher(matcher), checks.WithHostRoster(roster))
		eff, err := svc.EffectiveHost(ctx, org, host)
		if err != nil {
			t.Fatal(err)
		}
		want := legacyWinner(groups, defs)
		if len(eff) != 1 || eff[0].ID != want.ID {
			t.Fatalf("round %d: effective %+v, want %s", round, eff, want.ID)
		}
	}
}
