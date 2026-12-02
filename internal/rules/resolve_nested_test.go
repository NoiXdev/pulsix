package rules_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/grouptree/grouptreetest"
	"github.com/noixdev/pulsix/internal/rules"
)

// sharedCaseInput builds a shared precedence case (plan R1) as rules on one
// host in every group of the case. With a vantage entry the contested tuple
// is a vantage tuple, every entry a per-vantage rule, Vantage naming it.
func sharedCaseInput(c grouptreetest.Case) ([]rules.Rule, rules.HostContext, map[uuid.UUID]string) {
	ids, created := c.IDs()
	names := map[uuid.UUID]string{}
	host := rules.HostContext{HostID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(c.Name))}
	for _, g := range c.Groups {
		rank := rules.GroupRank{ID: ids[g.Name], Priority: g.Priority, CreatedAt: created[g.Name]}
		if g.Parent != "" {
			rank.ParentID = ids[g.Parent]
		}
		host.Groups = append(host.Groups, rank)
		names[rank.ID] = g.Name
	}
	tuple := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	if c.HasVantage() {
		tuple = rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	}
	host.Tuples = []rules.Tuple{tuple}
	var all []rules.Rule
	for i, e := range c.Entries {
		r := baseRule(tuple.CheckKey, tuple.Metric, rules.SeverityWarn)
		gid := ids[e.Group]
		r.Scope, r.GroupID, r.Enabled = rules.ScopeGroup, &gid, !e.Off
		r.Source = tuple.Metric + " > " + e.Value
		r.CreatedAt = fixedTime(i)
		if c.HasVantage() {
			r.PerVantage = true
			if e.Vantage {
				r.Vantage = "manager"
			}
		}
		all = append(all, r)
	}
	return all, host, names
}

func groupNames(rs []rules.Rule, names map[uuid.UUID]string) []string {
	var out []string
	for _, r := range rs {
		out = append(out, names[*r.GroupID])
	}
	return out
}

// TestResolveSharedCases runs the shared precedence table through the rule
// resolver (review focus 1 and 5): the non-transitive example, a
// descendant beating a higher-priority ancestor, conflicts flagged only for
// different values, switching off, and vantage specificity first.
func TestResolveSharedCases(t *testing.T) {
	for _, c := range grouptreetest.Cases {
		t.Run(c.Name, func(t *testing.T) {
			all, host, names := sharedCaseInput(c)
			view := rules.ResolveView(all, host)
			var got grouptreetest.Outcome
			switch {
			case len(view.Effective) == 1:
				e := view.Effective[0]
				got = grouptreetest.Outcome{Winner: names[*e.Winner.GroupID], Overridden: groupNames(e.Overrides, names),
					Conflict: groupNames(e.Conflict, names), SwitchedOff: groupNames(e.SwitchedOffBy, names)}
			case len(view.SwitchedOff) == 1:
				o := view.SwitchedOff[0]
				got = grouptreetest.Outcome{Overridden: groupNames(o.Blocked, names), SwitchedOff: groupNames(o.By, names)}
			default:
				t.Fatalf("view = %+v, want one effective or one switched-off tuple", view)
			}
			want := c.Want
			if got.Winner != want.Winner || !slices.Equal(got.Overridden, want.Overridden) ||
				!slices.Equal(got.Conflict, want.Conflict) || !slices.Equal(got.SwitchedOff, want.SwitchedOff) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

// TestResolveSwitchedOffLetsTheOrgRuleWin (R6): a switched-off descendant
// blocks its ancestors' group rules, not the organization's rule, which
// then wins as it would over a flat group's disabled rule — and the
// effective entry names the rule that switched the group layer off.
func TestResolveSwitchedOffLetsTheOrgRuleWin(t *testing.T) {
	linux, build := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tuple := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	host := rules.HostContext{HostID: uuid.Must(uuid.NewV7()), Tuples: []rules.Tuple{tuple},
		Groups: []rules.GroupRank{{ID: linux, CreatedAt: fixedTime(1)}, {ID: build, ParentID: linux, CreatedAt: fixedTime(2)}}}
	org := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
	parent := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
	parent.Scope, parent.GroupID = rules.ScopeGroup, &linux
	off := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
	off.Scope, off.GroupID, off.Enabled = rules.ScopeGroup, &build, false
	view := rules.ResolveView([]rules.Rule{org, parent, off}, host)
	if len(view.Effective) != 1 || view.Effective[0].Winner.ID != org.ID {
		t.Fatalf("effective = %+v, want the org rule", view.Effective)
	}
	e := view.Effective[0]
	if len(e.SwitchedOffBy) != 1 || e.SwitchedOffBy[0].ID != off.ID || len(e.Overrides) != 1 || e.Overrides[0].ID != parent.ID {
		t.Fatalf("switched off by %+v, overrides %+v", e.SwitchedOffBy, e.Overrides)
	}
	if len(view.SwitchedOff) != 0 {
		t.Fatalf("switched-off list = %+v, want none while a rule decides", view.SwitchedOff)
	}
	// Resolve itself, what the evaluation reads, is the effective list.
	if got := rules.Resolve([]rules.Rule{parent, off}, host); len(got) != 0 {
		t.Fatalf("Resolve = %+v, want no winner", got)
	}
}

// legacyResolve is Resolve as it was before backlog 4.1b, the golden
// oracle for flat installations: disabled rules dropped, then one strict
// order — scope, a named vantage, the group (priority, age, id), the rule
// (age, id).
func legacyResolve(all []rules.Rule, host rules.HostContext) map[string][]uuid.UUID {
	scopeRank := map[rules.Scope]int{rules.ScopeItem: 3, rules.ScopeHost: 2, rules.ScopeGroup: 1, rules.ScopeOrg: 0}
	ranks := map[uuid.UUID]rules.GroupRank{}
	for _, g := range host.Groups {
		ranks[g.ID] = g
	}
	var cands []rules.Rule
	for _, r := range all {
		if !r.Enabled {
			continue
		}
		if r.Scope == rules.ScopeGroup {
			if _, ok := ranks[*r.GroupID]; !ok {
				continue
			}
		}
		if (r.Scope == rules.ScopeHost) && *r.HostID != host.HostID {
			continue
		}
		cands = append(cands, r)
	}
	beats := func(a, b rules.Rule) bool {
		if scopeRank[a.Scope] != scopeRank[b.Scope] {
			return scopeRank[a.Scope] > scopeRank[b.Scope]
		}
		if a.Scope == rules.ScopeGroup && *a.GroupID != *b.GroupID {
			ga, gb := ranks[*a.GroupID], ranks[*b.GroupID]
			if ga.Priority != gb.Priority {
				return ga.Priority > gb.Priority
			}
			if !ga.CreatedAt.Equal(gb.CreatedAt) {
				return ga.CreatedAt.Before(gb.CreatedAt)
			}
			return bytes.Compare(ga.ID[:], gb.ID[:]) < 0
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return bytes.Compare(a.ID[:], b.ID[:]) < 0
	}
	out := map[string][]uuid.UUID{}
	for _, sev := range []rules.Severity{rules.SeverityWarn, rules.SeverityCrit} {
		var these []rules.Rule
		for _, r := range cands {
			if r.Severity == sev {
				these = append(these, r)
			}
		}
		slices.SortFunc(these, func(a, b rules.Rule) int {
			if beats(a, b) {
				return -1
			}
			if beats(b, a) {
				return 1
			}
			return 0
		})
		for _, r := range these {
			out[string(sev)] = append(out[string(sev)], r.ID)
		}
	}
	return out
}

// TestResolveMatchesLegacyOnFlatGroups (golden, review focus 2): with no
// parent anywhere, the winner and the shadowed rules, in order, are what
// the flat resolver produced — over random scopes, priorities, ages and
// enabled flags.
func TestResolveMatchesLegacyOnFlatGroups(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 3))
	tuple := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	for round := range 300 {
		host := rules.HostContext{HostID: uuid.Must(uuid.NewV7()), Tuples: []rules.Tuple{tuple}}
		for range 1 + r.IntN(4) {
			host.Groups = append(host.Groups, rules.GroupRank{ID: uuid.Must(uuid.NewV7()), Priority: r.IntN(3), CreatedAt: fixedTime(r.IntN(2))})
		}
		var all []rules.Rule
		for i := range 2 + r.IntN(6) {
			rule := baseRule("cpu", "cpu.used_pct", []rules.Severity{rules.SeverityWarn, rules.SeverityCrit}[r.IntN(2)])
			rule.Enabled = r.IntN(4) > 0
			rule.CreatedAt = fixedTime(r.IntN(3))
			rule.Source = fmt.Sprint(i)
			switch r.IntN(3) {
			case 0:
				g := host.Groups[r.IntN(len(host.Groups))].ID
				rule.Scope, rule.GroupID = rules.ScopeGroup, &g
			case 1:
				h := host.HostID
				rule.Scope, rule.HostID = rules.ScopeHost, &h
			}
			all = append(all, rule)
		}
		want := legacyResolve(all, host)
		got := map[string][]uuid.UUID{}
		for _, e := range rules.Resolve(all, host) {
			ids := []uuid.UUID{e.Winner.ID}
			for _, s := range e.Shadowed {
				ids = append(ids, s.ID)
			}
			got[string(e.Severity)] = ids
			if len(e.Conflict) > 0 && e.Winner.Scope != rules.ScopeGroup {
				t.Fatalf("round %d: a conflict on a non-group winner", round)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: got %v, want %v", round, got, want)
		}
	}
}
