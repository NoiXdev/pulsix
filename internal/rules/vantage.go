package rules

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/google/uuid"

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
// judged per vantage, and a vantage filter is "manager" or a canonical
// host id on a per-vantage rule only. The filter is checked for its form
// alone: a host deleted later leaves a rule that matches nothing.
//
// Window functions are allowed (backlog 3.140): a vantage's window reads
// that vantage's own series in probe_samples, which holds every reading a
// vantage reports — the combined result is a copy of one vantage's round
// (probes.combineVantages) — so every metric a window may name here (a
// numeric one of the rule's own, vantage-capable check, buildRule's other
// checks) has a series per vantage, and no metric needs refusing.
func validateVantage(in RuleInput, plugin string) error {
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

// VantageHosts answers whether a host belongs to an organization: the port
// the service checks an agent vantage through (backlog 3.77 fix round 1,
// review finding 2). Declared here, satisfied in internal/app.
type VantageHosts interface {
	HostInOrg(ctx context.Context, orgID, hostID uuid.UUID) (bool, error)
}

// WithVantageHosts makes Create, Update and Check refuse a rule whose
// vantage names a host that is not the organization's.
func WithVantageHosts(h VantageHosts) Option { return func(s *Service) { s.vantageHosts = h } }

// checkVantageHost refuses an agent vantage that is not a host of orgID:
// another organization's host, or none at all, would leave a rule that
// silently judges nothing. The manager and "every vantage" need no host.
func (s *Service) checkVantageHost(ctx context.Context, orgID uuid.UUID, vantage string) error {
	if s.vantageHosts == nil || vantage == "" || vantage == VantageManager {
		return nil
	}
	id, err := uuid.Parse(vantage)
	if err != nil {
		return invalidf("vantage must be %q or a host id in lower case", VantageManager)
	}
	ok, err := s.vantageHosts.HostInOrg(ctx, orgID, id)
	if err != nil {
		return fmt.Errorf("look up the vantage's host: %w", err)
	}
	if !ok {
		return invalidf("vantage names no host of this organization")
	}
	return nil
}

// splitWindowRequests separates the combined series' requests from the
// vantage points' (backlog 3.140 fix round 1), keeping each part's order.
func splitWindowRequests(reqs []WindowRequest) (combined, perVantage []WindowRequest) {
	for _, r := range reqs {
		if r.Vantage == "" {
			combined = append(combined, r)
		} else {
			perVantage = append(perVantage, r)
		}
	}
	return combined, perVantage
}

// mergeWindows is a and b in one map; either may be nil.
func mergeWindows(a, b map[WindowRequest]float64) map[WindowRequest]float64 {
	out := make(map[WindowRequest]float64, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// holdWindowedVantages is s.Tuples with every vantage tuple a winning rule
// of which names a window marked Held, when the per-vantage window read
// failed (backlog 3.140 fix round 1): such a tuple cannot be judged this
// time, so it is handled as a held tuple (held.go) — its stored state
// stands, unwritten, its alert neither closes nor moves — and the next
// evaluation judges it again. Every other tuple, a sibling of the same
// vantage item included, is judged as usual. It never aliases s.Tuples.
func holdWindowedVantages(s Snapshot) []TupleSnapshot {
	windowed := map[Tuple]bool{}
	for _, e := range s.Effective {
		if e.Tuple.Vantage != "" && (len(WindowKeys(e.Winner.Trigger)) > 0 || len(WindowKeys(e.Winner.Clear)) > 0) {
			windowed[e.Tuple] = true
		}
	}
	out := make([]TupleSnapshot, len(s.Tuples))
	for i, ts := range s.Tuples {
		if windowed[ts.Tuple] {
			ts.Held = true
		}
		out[i] = ts
	}
	return out
}
