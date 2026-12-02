package rules

import (
	"bytes"
	"sort"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/grouptree"
)

// treeOfRanks is the tree of a host's groups (backlog 4.1a).
func treeOfRanks(groups []GroupRank) grouptree.Tree {
	nodes := make([]grouptree.Node, len(groups))
	for i, g := range groups {
		nodes[i] = grouptree.Node{ID: g.ID, ParentID: g.ParentID}
	}
	return grouptree.New(nodes)
}

// ruleValue is what two group rules are compared by for a conflict (plan
// R9, fix round 1 I-3): the rule as it judges — its trigger and its clear
// condition, formatted from the parsed trees so spelling does not count,
// and how long it must hold. Format of the zero Node is "".
func ruleValue(r Rule) string {
	return Format(r.Trigger) + "\x00" + Format(r.Clear) + "\x00" + r.For.String()
}

// decidePrecedence is one (tuple, severity)'s outcome. Enabled item and host rules
// beat every group as always; otherwise the group layer is decided by
// decideGroups, a vantage-naming class first (backlog 3.77, R2). An empty
// group layer leaves the organization's rule to decide — unless a
// disabled rule of a nested group switched the tuple off (pre-review
// ruling 1): then no rule decides, the organization's included, and off
// names the switch-off and every rule it blocked. A disabled rule of a
// top-level group switches nothing off, as before nesting.
// Shadowed keeps Resolve's long-standing order (candidate.beats) over the
// enabled losers.
func decidePrecedence(tree grouptree.Tree, cands []candidate) (e Effective, off *SwitchedOff, ok bool) {
	var enabled, group []candidate
	for _, c := range cands {
		if c.rule.Enabled {
			enabled = append(enabled, c)
		}
		if c.rule.Scope == ScopeGroup {
			group = append(group, c)
		}
	}
	sort.Slice(enabled, func(i, j int) bool { return enabled[i].beats(enabled[j]) })

	var winner *Rule
	var blocked, blockedBy []Rule
	if len(enabled) > 0 && scopeRank(enabled[0].rule.Scope) > scopeRank(ScopeGroup) {
		winner = &enabled[0].rule
	} else {
		for _, named := range []bool{true, false} {
			var class []candidate
			for _, c := range group {
				if (c.rule.Vantage != "") != named {
					continue
				}
				// A switch-off of a more specific class (fix round 1, I-1)
				// means "no rule for this vantage here": the same group's
				// and its ancestors' rules of a less specific class are
				// blocked too.
				if switchedOffAbove(tree, c.group.ID, blockedBy) {
					if c.rule.Enabled {
						blocked = append(blocked, c.rule)
					}
					continue
				}
				class = append(class, c)
			}
			if len(class) == 0 {
				continue
			}
			w, overridden, switchedOff, conflict := decideGroups(tree, class)
			blocked, blockedBy = append(blocked, overridden...), append(blockedBy, switchedOff...)
			if w != nil {
				winner, e.Conflict = w, conflict
				break
			}
		}
		if winner == nil && len(blockedBy) > 0 {
			var orgRules []Rule
			for _, c := range enabled {
				if c.rule.Scope == ScopeOrg {
					orgRules = append(orgRules, c.rule)
				}
			}
			// Only a switch-off that displaced a rule is named (fix round
			// 1, M-5): with an organization rule every nested switch-off
			// displaced it; otherwise only those above which a group rule
			// was blocked.
			by := displacing(tree, blockedBy, blocked)
			if len(orgRules) > 0 {
				by = blockedBy
			}
			if len(by) == 0 {
				return Effective{}, nil, false
			}
			return Effective{}, &SwitchedOff{By: by, Blocked: append(blocked, orgRules...)}, false
		}
		if winner == nil {
			for i, c := range enabled {
				if c.rule.Scope == ScopeOrg {
					winner = &enabled[i].rule
					break
				}
			}
		}
	}
	if winner == nil {
		return Effective{}, nil, false
	}
	e.Winner, e.Overrides, e.SwitchedOffBy = *winner, blocked, displacing(tree, blockedBy, blocked)
	for _, c := range enabled {
		if c.rule.ID != winner.ID {
			e.Shadowed = append(e.Shadowed, c.rule)
		}
	}
	return e, nil, true
}

// switchedOffAbove reports whether group is one of the switched-off rules'
// groups or an ancestor of one.
func switchedOffAbove(tree grouptree.Tree, group uuid.UUID, offs []Rule) bool {
	for _, o := range offs {
		if o.GroupID != nil && (*o.GroupID == group || tree.IsAncestor(group, *o.GroupID)) {
			return true
		}
	}
	return false
}

// displacing keeps the switched-off rules that blocked one of blocked: a
// rule of their own group or of an ancestor.
func displacing(tree grouptree.Tree, offs, blocked []Rule) []Rule {
	var out []Rule
	for _, o := range offs {
		for _, b := range blocked {
			if b.GroupID != nil && o.GroupID != nil && (*b.GroupID == *o.GroupID || tree.IsAncestor(*b.GroupID, *o.GroupID)) {
				out = append(out, o)
				break
			}
		}
	}
	return out
}

// decideGroups decides one specificity class of group rules. A group with
// several rules for the tuple is reduced to one first (plan R8: an enabled
// rule before a disabled one, then the older, then the smaller id).
func decideGroups(tree grouptree.Tree, class []candidate) (winner *Rule, overridden, switchedOff, conflict []Rule) {
	best := map[uuid.UUID]candidate{}
	for _, c := range class {
		cur, seen := best[c.group.ID]
		if !seen || groupRuleBefore(c.rule, cur.rule) {
			best[c.group.ID] = c
		}
	}
	reps := make([]candidate, 0, len(best))
	for _, c := range best {
		reps = append(reps, c)
	}
	gc := make([]grouptree.Candidate, len(reps))
	for i, c := range reps {
		gc[i] = grouptree.Candidate{Group: c.group.ID, Priority: c.group.Priority, CreatedAt: c.group.CreatedAt, Off: !c.rule.Enabled, Value: ruleValue(c.rule)}
	}
	d := tree.Decide(gc)
	pick := func(idx []int) []Rule {
		out := make([]Rule, 0, len(idx))
		for _, i := range idx {
			out = append(out, reps[i].rule)
		}
		return out
	}
	if d.Winner >= 0 {
		winner = &reps[d.Winner].rule
	}
	// A disabled ancestor rule displaced nothing, so it is not named as
	// overridden (fix round 1, M-5).
	for _, r := range pick(d.Overridden) {
		if r.Enabled {
			overridden = append(overridden, r)
		}
	}
	return winner, overridden, pick(d.SwitchedOff), pick(d.Conflict)
}

// groupRuleBefore orders two rules of one group for one tuple.
func groupRuleBefore(a, b Rule) bool {
	if a.Enabled != b.Enabled {
		return a.Enabled
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return bytes.Compare(a.ID[:], b.ID[:]) < 0
}
