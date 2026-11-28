package rules

import (
	"cmp"
	"regexp"
	"slices"

	"github.com/noixdev/pulsix/internal/checkplugins"
)

// VantageManager is the vantage of the Pulsix server's own probe (backlog
// 3.13a, probes.VantageManager); every other vantage is an agent's host id.
const VantageManager = "manager"

// vantagePattern is the form a vantage takes in probe_current and in the
// CHECKs of migration 00148: "manager" or a canonical, lower-case host id.
var vantagePattern = regexp.MustCompile(`^(manager|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// validateVantage checks a rule's per-vantage choice (backlog 3.77, plan
// R3, R4): only a metric of a plugin with agent vantage points can be
// judged per vantage, without window functions (per-vantage history is not
// aggregated per tick), and a vantage filter is "manager" or a canonical
// host id on a per-vantage rule only. The filter is checked for its form
// alone: a host deleted later leaves a rule that matches nothing.
func validateVantage(in RuleInput, plugin string, trees ...Node) error {
	if in.Vantage != "" {
		if !in.PerVantage {
			return invalidf("vantage is only for a per_vantage rule")
		}
		if !vantagePattern.MatchString(in.Vantage) {
			return invalidf("vantage must be %q or a host id in lower case", VantageManager)
		}
	}
	if !in.PerVantage {
		return nil
	}
	if !checkplugins.SupportsVantages(plugin) {
		return invalidf("per_vantage is only for a metric of a check probed from several vantage points; %q is not", plugin)
	}
	for _, tree := range trees {
		if len(WindowKeys(tree)) > 0 {
			return invalidf("window functions are not available in a per_vantage rule; use for_duration")
		}
	}
	return nil
}

// judgesVantage reports whether rule r competes for a tuple of vantage v
// (backlog 3.77, R1): a combined rule judges only the combined tuple
// (v == ""), a per-vantage rule only vantage tuples — every one, or the
// one it names.
func judgesVantage(r Rule, v string) bool {
	if !r.PerVantage {
		return v == ""
	}
	return v != "" && (r.Vantage == "" || r.Vantage == v)
}

// inputKey is what buildInputs groups sibling metrics by: an item as one
// vantage point saw it. The combined tuples of an item share the vantage
// "", so for them it is ItemKey exactly; two vantage points of one item
// never read each other's values (backlog 3.77).
type inputKey struct {
	ItemKey
	Vantage string
}

func inputKeyOf(t Tuple) inputKey { return inputKey{ItemKey: itemKeyOf(t), Vantage: t.Vantage} }

// combinedOnly is states without the vantage states, which the host's
// roll-up leaves out (backlog 3.77, R7). It never aliases states.
func combinedOnly(states []TupleState) []TupleState {
	out := make([]TupleState, 0, len(states))
	for _, st := range states {
		if st.Tuple.Vantage == "" {
			out = append(out, st)
		}
	}
	return out
}

// vanishedVantages are the stored vantage states whose tuple this
// evaluation did not load (backlog 3.77, R8): the vantage point was pruned
// (agent gone, offline, opted out, group changed, manager switched off) or
// no per-vantage rule reaches it any more. Their rows are dropped, so the
// sweep closes their alerts stale; a combined tuple that is not loaded
// keeps its row, as it always has. Sorted, since Previous is a map.
func vanishedVantages(s Snapshot) []Tuple {
	loaded := make(map[Tuple]bool, len(s.Tuples))
	for _, ts := range s.Tuples {
		loaded[ts.Tuple] = true
	}
	var out []Tuple
	for t := range s.Previous {
		if t.Vantage != "" && !loaded[t] {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b Tuple) int {
		return cmp.Or(cmp.Compare(a.CheckKey, b.CheckKey), cmp.Compare(a.Item, b.Item),
			cmp.Compare(a.Metric, b.Metric), cmp.Compare(a.Vantage, b.Vantage))
	})
	return out
}
