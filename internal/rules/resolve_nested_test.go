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
	if c.Org != "" {
		r := baseRule(tuple.CheckKey, tuple.Metric, rules.SeverityWarn)
		r.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(c.Name+"/org"))
		r.Source = tuple.Metric + " > " + c.Org
		r.Trigger = mustParse(r.Source)
		r.PerVantage = c.HasVantage()
		all = append(all, r)
	}
	for i, e := range c.Entries {
		r := baseRule(tuple.CheckKey, tuple.Metric, rules.SeverityWarn)
		gid := ids[e.Group]
		r.Scope, r.GroupID, r.Enabled = rules.ScopeGroup, &gid, !e.Off
		r.Source = tuple.Metric + " > " + e.Value
		r.Trigger = mustParse(r.Source)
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

// mustParse parses a rule expression a test builds itself.
func mustParse(src string) rules.Node {
	n, err := rules.Parse(src)
	if err != nil {
		panic(err) //nolint:forbidigo // a test's own fixed expression
	}
	return n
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
				got = grouptreetest.Outcome{Overridden: groupNames(e.Overrides, names),
					Conflict: groupNames(e.Conflict, names), SwitchedOff: groupNames(e.SwitchedOffBy, names)}
				if e.Winner.Scope == rules.ScopeOrg {
					got.Winner = grouptreetest.OrgWinner
				} else {
					got.Winner = names[*e.Winner.GroupID]
				}
			case len(view.SwitchedOff) == 1:
				o := view.SwitchedOff[0]
				var blockedGroups []rules.Rule
				for _, r := range o.Blocked {
					if r.Scope == rules.ScopeGroup {
						blockedGroups = append(blockedGroups, r)
					}
				}
				got = grouptreetest.Outcome{Overridden: groupNames(blockedGroups, names), SwitchedOff: groupNames(o.By, names)}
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

// TestResolveSwitchedOffBlocksTheOrgRule (pre-review ruling 1): a
// disabled rule in a group with a parent switches the tuple off for the
// group's hosts — its ancestors' rules and the organization's rule alike —
// and the view names what it blocked; Resolve, what the evaluation reads,
// has no winner. A disabled rule in a top-level group still lets the
// organization's rule decide.
func TestResolveSwitchedOffBlocksTheOrgRule(t *testing.T) {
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
	if len(view.Effective) != 0 || len(view.SwitchedOff) != 1 {
		t.Fatalf("view = %+v, want the tuple switched off", view)
	}
	o := view.SwitchedOff[0]
	blocked := map[uuid.UUID]bool{}
	for _, r := range o.Blocked {
		blocked[r.ID] = true
	}
	if len(o.By) != 1 || o.By[0].ID != off.ID || !blocked[parent.ID] || !blocked[org.ID] || len(o.Blocked) != 2 {
		t.Fatalf("switched off = %+v, want by the child, blocking the parent's and the org rule", o)
	}
	if got := rules.Resolve([]rules.Rule{org, parent, off}, host); len(got) != 0 {
		t.Fatalf("Resolve = %+v, want no winner", got)
	}
	// A host rule still beats every group, a switch-off included.
	h := host.HostID
	own := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
	own.Scope, own.HostID = rules.ScopeHost, &h
	if got := rules.Resolve([]rules.Rule{org, parent, off, own}, host); len(got) != 1 || got[0].Winner.ID != own.ID {
		t.Fatalf("Resolve with a host rule = %+v, want the host rule", got)
	}
	// Flat: a disabled top-level group rule has no effect.
	flat := rules.HostContext{HostID: host.HostID, Tuples: host.Tuples, Groups: []rules.GroupRank{{ID: linux, CreatedAt: fixedTime(1)}}}
	offFlat := off
	offFlat.GroupID = &linux
	if got := rules.Resolve([]rules.Rule{org, offFlat}, flat); len(got) != 1 || got[0].Winner.ID != org.ID {
		t.Fatalf("flat Resolve = %+v, want the org rule", got)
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

// TestResolveNamesOnlyWhatWasDisplaced (fix round 1, M-5): a switch-off
// or an override is named only when it displaced a rule — not a disabled
// rule whose ancestors hold none, and not a disabled ancestor rule.
func TestResolveNamesOnlyWhatWasDisplaced(t *testing.T) {
	a, b, c := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tuple := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	host := rules.HostContext{HostID: uuid.Must(uuid.NewV7()), Tuples: []rules.Tuple{tuple}, Groups: []rules.GroupRank{
		{ID: a, CreatedAt: fixedTime(1)}, {ID: b, ParentID: a, CreatedAt: fixedTime(2)}, {ID: c, Priority: -1, CreatedAt: fixedTime(3)},
	}}
	groupRule := func(g uuid.UUID, enabled bool) rules.Rule {
		r := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
		r.Scope, r.GroupID, r.Enabled = rules.ScopeGroup, &g, enabled
		return r
	}
	// B is switched off but A holds no rule: nothing was displaced.
	view := rules.ResolveView([]rules.Rule{groupRule(b, false), groupRule(c, true)}, host)
	if len(view.Effective) != 1 || len(view.Effective[0].SwitchedOffBy) != 0 {
		t.Fatalf("effective = %+v, want C without a switch-off named", view.Effective)
	}
	// Nothing at all decides and nothing was displaced: no entry.
	if view := rules.ResolveView([]rules.Rule{groupRule(b, false)}, host); len(view.SwitchedOff) != 0 || len(view.Effective) != 0 {
		t.Fatalf("view = %+v, want nothing", view)
	}
	// A disabled ancestor rule is not "overridden".
	child := groupRule(b, true)
	view = rules.ResolveView([]rules.Rule{groupRule(a, false), child}, host)
	if len(view.Effective) != 1 || view.Effective[0].Winner.ID != child.ID || len(view.Effective[0].Overrides) != 0 {
		t.Fatalf("effective = %+v, want B overriding nothing", view.Effective)
	}
}

// TestResolveConflictComparesTheParsedRule (fix round 1, I-3): a conflict
// compares the rule as it judges — trigger, clear condition and duration —
// so two rules that differ only in their clear condition conflict, and
// two that differ only in spelling do not.
func TestResolveConflictComparesTheParsedRule(t *testing.T) {
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tuple := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	host := rules.HostContext{HostID: uuid.Must(uuid.NewV7()), Tuples: []rules.Tuple{tuple}, Groups: []rules.GroupRank{
		{ID: a, CreatedAt: fixedTime(1)}, {ID: b, CreatedAt: fixedTime(2)},
	}}
	parse := func(src string) rules.Node {
		t.Helper()
		n, err := rules.Parse(src)
		if err != nil {
			t.Fatalf("parse %q: %v", src, err)
		}
		return n
	}
	rule := func(g uuid.UUID, src, clear string) rules.Rule {
		r := baseRule("cpu", "cpu.used_pct", rules.SeverityWarn)
		r.Scope, r.GroupID, r.Source, r.Trigger = rules.ScopeGroup, &g, src, parse(src)
		if clear != "" {
			r.Clear = parse(clear)
		}
		return r
	}
	got := rules.Resolve([]rules.Rule{rule(a, "cpu.used_pct > 80", "cpu.used_pct < 70"), rule(b, "cpu.used_pct > 80", "cpu.used_pct < 50")}, host)
	if len(got) != 1 || len(got[0].Conflict) != 2 {
		t.Fatalf("differing clear = %+v, want a conflict", got)
	}
	got = rules.Resolve([]rules.Rule{rule(a, "cpu.used_pct > 80", ""), rule(b, "cpu.used_pct>80", "")}, host)
	if len(got) != 1 || len(got[0].Conflict) != 0 {
		t.Fatalf("differing spelling = %+v, want no conflict", got)
	}
}
