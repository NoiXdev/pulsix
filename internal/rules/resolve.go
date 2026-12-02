// Resolve turns the rules Task 4's Store persists into what actually
// judges one host today (v0.3b-2 spec, "Precedence and the effective
// view"): for each (check_key, item, metric, severity) tuple, the winning
// rule along item > host > group > org, and the rules it shadowed. This is
// the most consequential correctness surface in the milestone after the
// state machine itself — a resolution that depended on map or slice
// iteration order would flap a tuple's state for reasons no operator could
// diagnose — which is why every tie-break below is a strict total order,
// pinned by a table-driven test (including one that resolves the same
// input a hundred times from a shuffled slice) rather than trusted to read
// correctly. Resolve itself is pure: no IO, no clock, nothing but the
// rules and the host's own context.
package rules

import (
	"bytes"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Tuple is what a state is about: one metric of one item of one check on
// one host, as one vantage point saw it (backlog 3.77). Vantage is "" for
// the check's own (combined) result — every tuple before 3.77, and every
// tuple of a check without vantage points — and "manager" or an agent's
// host id for one vantage point's result (probe_current's identity, 3.13a).
type Tuple struct {
	CheckKey string
	Item     string
	Metric   string
	Vantage  string
}

// GroupRank is a monitoring group reduced to what the among-groups
// tie-break needs. internal/rules never imports internal/checks (the two
// packages own different concerns and a dependency edge between them would
// make either untestable in isolation); internal/app adapts
// []checks.Group into []GroupRank at the wiring point.
//
// ParentID is the group's parent (uuid.Nil at the top level, backlog
// 4.1a). A host in a group is in every ancestor of it too, so a host's
// ranks always hold the ancestors precedence needs.
type GroupRank struct {
	ID        uuid.UUID
	ParentID  uuid.UUID
	Priority  int
	CreatedAt time.Time
}

// beats is a strict total order over GroupRank — the same one
// checks.Group.beats already implements (higher priority, then the older
// group, then the smaller id byte for byte) — so a maximum computed over a
// set of groups never depends on iteration order. Mirrored here rather
// than shared, since GroupRank and checks.Group are deliberately different
// types in different packages.
func (g GroupRank) beats(other GroupRank) bool {
	if g.Priority != other.Priority {
		return g.Priority > other.Priority
	}
	if !g.CreatedAt.Equal(other.CreatedAt) {
		return g.CreatedAt.Before(other.CreatedAt)
	}
	return bytes.Compare(g.ID[:], other.ID[:]) < 0
}

// HostContext is everything Resolve needs to know about one host to judge
// an organization's rules against it.
type HostContext struct {
	HostID uuid.UUID
	// Groups is the groups this host is in (selector matches + added −
	// excluded, backlog 4.1) — the same
	// membership internal/checks's resolver already computes to expand a
	// group into hosts (checks.Service.GroupsForHost), so a host can never
	// receive a group's rules without also receiving that group's checks.
	// A group-scoped rule whose GroupID is not in this slice does not
	// apply to this host at all, the same way a group the host is no
	// longer in stops contributing its check definitions.
	Groups []GroupRank
	// Tuples is what the host actually reports today.
	Tuples []Tuple
}

// Effective is the outcome for one (tuple, severity): who decided it and
// who was overruled.
type Effective struct {
	Tuple    Tuple
	Severity Severity
	Winner   Rule
	// Shadowed holds the losers in the same order Resolve considered them,
	// nearest scope first — the same order candidate.beats already sorts
	// by, since scope precedence is its primary key.
	Shadowed []Rule
	// Observed is false when an item-scoped rule names an item the host no
	// longer reports. The rule still appears, labelled, rather than
	// vanishing from the view — the same "survives its item" contract
	// check_current gives a vanished mount.
	Observed bool
	// Overrides are the ancestors' group rules a descendant group's rule
	// overrode or switched off (backlog 4.1b), in rank order.
	Overrides []Rule
	// Conflict is set when a group rule won only by the age/id fallback
	// over groups of equal priority holding a different rule: every tied
	// rule, the winner first.
	Conflict []Rule
	// SwitchedOffBy are disabled rules of nested groups that switched their
	// ancestors' rules off while a rule of another branch still decides.
	SwitchedOffBy []Rule
}

// SwitchedOff is a tuple's severity no rule decides because a disabled
// rule of a group with a parent switched it off (backlog 4.1b, pre-review
// ruling 1): By switched it off, Blocked are the rules it blocked — its
// ancestors' group rules in rank order, then the organization's.
type SwitchedOff struct {
	Tuple    Tuple
	Severity Severity
	By       []Rule
	Blocked  []Rule
}

// View is ResolveView's answer: what decides, and what was switched off.
type View struct {
	Effective   []Effective
	SwitchedOff []SwitchedOff
}

// scopeRank orders Scope for the precedence table item > host > group >
// org: a higher number always outranks a lower one.
func scopeRank(s Scope) int {
	switch s {
	case ScopeItem:
		return 3
	case ScopeHost:
		return 2
	case ScopeGroup:
		return 1
	default: // ScopeOrg
		return 0
	}
}

// candidate is one rule competing for one tuple's severity, carrying the
// GroupRank it needs for the among-groups tie-break (the zero GroupRank
// when the rule is not group-scoped, where it plays no part in beats).
type candidate struct {
	rule  Rule
	group GroupRank
}

// beats is Resolve's own strict total order over candidates: scope first
// (item > host > group > org, the design's own precedence table), then —
// for two candidates scoped to two distinct groups — GroupRank.beats
// exactly as it stands, and otherwise (two rules at the same non-group
// scope, or two rules bound to the very same group, neither of which the
// schema forbids) the older rule and then its own smaller id. No two
// distinct rules ever compare equal under this order — CreatedAt ties
// still resolve on Rule.ID, which is unique — so a maximum computed over
// it never depends on the order its candidates are visited in.
func (c candidate) beats(other candidate) bool {
	if r, o := scopeRank(c.rule.Scope), scopeRank(other.rule.Scope); r != o {
		return r > o
	}
	// At one scope a per-vantage rule naming the vantage is more specific
	// than one for every vantage (backlog 3.77, R2); combined rules never
	// compete with per-vantage ones, so this only ever orders the latter.
	if a, b := c.rule.Vantage != "", other.rule.Vantage != ""; a != b {
		return a
	}
	if c.rule.Scope == ScopeGroup && c.group.ID != other.group.ID {
		return c.group.beats(other.group)
	}
	if !c.rule.CreatedAt.Equal(other.rule.CreatedAt) {
		return c.rule.CreatedAt.Before(other.rule.CreatedAt)
	}
	return bytes.Compare(c.rule.ID[:], other.rule.ID[:]) < 0
}

// itemCheckKey is the check key an item-scoped rule judges: its own
// ItemCheckKey, or the plugin's key when it names none — every item rule
// written before backlog 3.13e.
func itemCheckKey(r Rule) string {
	if r.ItemCheckKey != "" {
		return r.ItemCheckKey
	}
	return r.CheckKey
}

// tupleSeverity keys the per-(tuple, severity) grouping Resolve reduces
// over — one independent decision per severity, per the design's own
// "Rule granularity" (warn and crit are two rows, resolved independently,
// never one row whose two thresholds could disagree about who decided it).
type tupleSeverity struct {
	tuple    Tuple
	severity Severity
}

// Resolve picks a winner per (tuple, severity) along item > host > group >
// org. Disabled rules are dropped before precedence, so disabling a
// host-scoped rule lets the group's rule win rather than leaving the
// metric unjudged. rules is an organization's whole rule set, not
// pre-filtered to one host by the caller: Resolve itself ignores a
// host-scoped or item-scoped rule bound to a different host, and a
// group-scoped rule bound to a group absent from host.Groups (one this
// host is no longer in: its selector stopped matching, or it was excluded).
//
// An org-, group- or host-scoped rule competes for every tuple whose
// metric is its own, whatever the tuple's check key; an item-scoped rule
// names one tuple, under its ItemCheckKey or else the plugin's key. A
// per-vantage rule (backlog 3.77) competes only for vantage tuples (every
// vantage, or the one it names) and every other rule only for combined
// ones, so the two never shadow each other (judgesVantage).
//
// An item-scoped rule always produces an Effective for the tuple it names,
// even when that tuple is not in host.Tuples — Observed is false in that
// case, but the rule is never silently dropped. A rule at any other scope
// contributes only to tuples host.Tuples actually reports; one whose
// metric no tuple reports yields no Effective at all, since it names no
// single tuple that could survive on its own.
func Resolve(rules []Rule, host HostContext) []Effective {
	return ResolveView(rules, host).Effective
}

// ResolveView is Resolve with the tuples a switched-off descendant rule
// left undecided, for the effective-rules view (plan R20). Among group
// rules it decides by grouptree.Decide (backlog 4.1b): a rule naming a
// vantage before one for every vantage (each class decided on its own),
// then descendants override ancestors, a disabled descendant rule blocks
// its ancestors' rules, and among unrelated groups the higher priority,
// the older group, the smaller id — a tie on priority between different
// rules flagged as a conflict. Without nesting this is exactly the order
// Resolve always used.
func ResolveView(rules []Rule, host HostContext) View {
	groupByID := make(map[uuid.UUID]GroupRank, len(host.Groups))
	for _, g := range host.Groups {
		groupByID[g.ID] = g
	}
	observed := make(map[Tuple]bool, len(host.Tuples))
	for _, t := range host.Tuples {
		observed[t] = true
	}

	candidates := map[tupleSeverity][]candidate{}
	addCandidate := func(t Tuple, r Rule, g GroupRank) {
		k := tupleSeverity{tuple: t, severity: r.Severity}
		candidates[k] = append(candidates[k], candidate{rule: r, group: g})
	}
	// Metric alone decides, never the tuple's check key (backlog 3.13e): a
	// metric name belongs to exactly one plugin (checkplugins'
	// TestNoTwoPluginsShareAMetricName), so a tuple reporting the rule's
	// metric comes from a check of the rule's plugin, whatever key that
	// check runs under — a second nginx check is judged like the first.
	addToEveryMatchingTuple := func(r Rule, g GroupRank) {
		for _, t := range host.Tuples {
			if t.Metric == r.Metric && judgesVantage(r, t.Vantage) {
				addCandidate(t, r, g)
			}
		}
	}

	// A per-vantage item rule names every vantage of its item the host
	// reports, or just its own vantage; one naming its vantage is listed
	// on that tuple even when the vantage does not report (Observed false,
	// as for any item rule), one for every vantage then names no tuple —
	// it must never fall back to the combined one.
	addItemVantages := func(r Rule) {
		key := itemCheckKey(r)
		if r.Vantage != "" {
			addCandidate(Tuple{CheckKey: key, Item: r.Item, Metric: r.Metric, Vantage: r.Vantage}, r, GroupRank{})
			return
		}
		for _, t := range host.Tuples {
			if t.CheckKey == key && t.Item == r.Item && t.Metric == r.Metric && t.Vantage != "" {
				addCandidate(t, r, GroupRank{})
			}
		}
	}

	for _, r := range rules {
		// A disabled group rule stays a candidate: it blocks its
		// ancestors' rules (backlog 4.1b). Every other disabled rule is
		// dropped before precedence, as always.
		if !r.Enabled && r.Scope != ScopeGroup {
			continue
		}
		switch r.Scope {
		case ScopeOrg:
			addToEveryMatchingTuple(r, GroupRank{})
		case ScopeGroup:
			if r.GroupID == nil {
				continue // unreachable given Service.buildRule's own validation, guarded rather than trusted
			}
			g, matched := groupByID[*r.GroupID]
			if !matched {
				continue // this host is not one of the group's hosts
			}
			addToEveryMatchingTuple(r, g)
		case ScopeHost:
			if r.HostID == nil || *r.HostID != host.HostID {
				continue
			}
			addToEveryMatchingTuple(r, GroupRank{})
		case ScopeItem:
			if r.HostID == nil || *r.HostID != host.HostID {
				continue
			}
			if r.PerVantage {
				addItemVantages(r)
				continue
			}
			addCandidate(Tuple{CheckKey: itemCheckKey(r), Item: r.Item, Metric: r.Metric}, r, GroupRank{})
		}
	}

	tree := treeOfRanks(host.Groups)
	view := View{Effective: make([]Effective, 0, len(candidates))}
	for k, cands := range candidates {
		e, off, ok := decidePrecedence(tree, cands)
		if !ok {
			if off != nil {
				off.Tuple, off.Severity = k.tuple, k.severity
				view.SwitchedOff = append(view.SwitchedOff, *off)
			}
			continue
		}
		e.Tuple, e.Severity, e.Observed = k.tuple, k.severity, observed[k.tuple]
		view.Effective = append(view.Effective, e)
	}
	out := view.Effective

	// The map above is built and ranged over in no promised order; sort the
	// result into one fixed, deterministic order (by tuple, then severity)
	// so that two calls with the same input — however differently ordered
	// — always compare equal, not merely contain the same elements.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Tuple, out[j].Tuple
		if a.CheckKey != b.CheckKey {
			return a.CheckKey < b.CheckKey
		}
		if a.Item != b.Item {
			return a.Item < b.Item
		}
		if a.Metric != b.Metric {
			return a.Metric < b.Metric
		}
		if a.Vantage != b.Vantage {
			return a.Vantage < b.Vantage
		}
		return out[i].Severity < out[j].Severity
	})
	sort.Slice(view.SwitchedOff, func(i, j int) bool {
		a, b := view.SwitchedOff[i], view.SwitchedOff[j]
		if a.Tuple != b.Tuple {
			return tupleLess(a.Tuple, b.Tuple)
		}
		return a.Severity < b.Severity
	})
	return view
}

func tupleLess(a, b Tuple) bool {
	if a.CheckKey != b.CheckKey {
		return a.CheckKey < b.CheckKey
	}
	if a.Item != b.Item {
		return a.Item < b.Item
	}
	if a.Metric != b.Metric {
		return a.Metric < b.Metric
	}
	return a.Vantage < b.Vantage
}
