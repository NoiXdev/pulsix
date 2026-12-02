package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/rules"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// A host's effective rules and a group rule's conflicts (v0.3b-2 "Host
// page, effective rules panel"; backlog 4.1b): who decides each tuple,
// what it overrode or shadowed, and where groups of equal priority tie.

// effectiveRuleDTO is one (tuple, severity) decision of the effective view:
// who won, who they shadowed, and whether the tuple is still one the host
// actually reports.
type effectiveRuleDTO struct {
	CheckKey string    `json:"check_key" doc:"The key of the check that reports this tuple, which may differ from the winner's check_key (the plugin's)"`
	Item     string    `json:"item,omitempty"`
	Metric   string    `json:"metric"`
	Severity string    `json:"severity" enum:"warn,crit"`
	Winner   ruleDTO   `json:"winner"`
	Shadowed []ruleDTO `json:"shadowed"`
	Observed bool      `json:"observed" doc:"False when an item-scoped rule names a tuple (check key and item) the host does not report"`
	// Nested monitoring groups (backlog 4.1b).
	OriginPath    []string          `json:"origin_path,omitempty" doc:"For a group rule: the winning group's ancestors and the group itself, root first"`
	Overrides     []groupRuleRefDTO `json:"overrides" doc:"The ancestor groups' rules the winning group's rule overrode, or that a disabled rule of a child group switched off"`
	Conflict      []groupRuleRefDTO `json:"conflict" doc:"Set when groups of equal priority hold different rules and the older group won only by that: every tied rule, the winner first"`
	SwitchedOffBy []groupRuleRefDTO `json:"switched_off_by" doc:"Disabled rules of child groups that switched their parents' rules off while a rule of another group, not above or below them, still decides"`
}

// groupRuleRefDTO is a group-scoped rule with its group's path.
type groupRuleRefDTO struct {
	RuleID     string   `json:"rule_id"`
	Name       string   `json:"name"`
	GroupID    string   `json:"group_id"`
	GroupPath  []string `json:"group_path" doc:"The group's ancestors and the group itself, root first"`
	Expression string   `json:"expression" doc:"The rule as written"`
	ForSeconds int      `json:"for_seconds"`
	Enabled    bool     `json:"enabled"`
}

// switchedOffDTO is a tuple no rule judges because a disabled rule of a
// group with a parent switched it off, the inherited group rules and the
// organization's rule included.
type switchedOffDTO struct {
	CheckKey string            `json:"check_key"`
	Item     string            `json:"item,omitempty"`
	Metric   string            `json:"metric"`
	Severity string            `json:"severity" enum:"warn,crit"`
	By       []groupRuleRefDTO `json:"by"`
	Blocked  []groupRuleRefDTO `json:"blocked" doc:"The rules it switched off: the parent groups' rules, then the organization's (group_id empty)"`
}

type effectiveRulesOutput struct {
	Body struct {
		Effective   []effectiveRuleDTO `json:"effective"`
		SwitchedOff []switchedOffDTO   `json:"switched_off" doc:"Tuples a disabled rule of a nested monitoring group switched off for this host: no group rule above it and no organization rule judges them. A disabled rule of a top-level group switches nothing off"`
	}
}

type ruleConflictHostDTO struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	With []groupRuleRefDTO `json:"with" doc:"The tied rules on this host, the winner first"`
}

type ruleConflictsOutput struct {
	Body struct {
		Hosts []ruleConflictHostDTO `json:"hosts" doc:"The hosts where this group rule ties with a different rule of a group of equal priority; empty for a rule that is not group-scoped"`
	}
}

// toGroupRanks adapts checks.Service.GroupsForHost's result to what
// rules.Resolve needs — the same three fields internal/app's own adapter
// (rules_ports.go, NewRulesHostChecks) extracts for the evaluation ticker.
// Mirrored here rather than shared: internal/api cannot import internal/app
// (which itself imports internal/api's Deps-adjacent wiring types), and the
// conversion is three fields wide.
func toGroupRanks(groups []checks.Group) []rules.GroupRank {
	out := make([]rules.GroupRank, len(groups))
	for i, g := range groups {
		out[i] = rules.GroupRank{ID: g.ID, ParentID: g.Parent(), Priority: g.Priority, CreatedAt: g.CreatedAt}
	}
	return out
}

// toTuples adapts a host's current values to the tuples rules.Resolve
// judges against, keeping only the ones whose check still resolves an
// interval. checks.Current is already one row per (check_key, item,
// metric) — the store's own primary key — so no deduplication is needed.
//
// The filter is the same one currentTupleStates applies to the host page's
// states (host_check_handlers.go), from the same source, and for the same
// reason: a check_current row outlives the definition that produced it
// (backlog 3.28), and a tuple whose check was disabled or deleted is one
// the evaluator stopped judging from that moment on. Listing a winner and
// its shadowed rules for such a tuple here while the host page does not
// show the tuple at all would be two reads of one host disagreeing about
// which of its tuples exist.
//
// Items are filtered too (backlog 3.56): a mount taken off a disk check's
// list is no longer judged since 3.55, so it is not listed here either. The
// predicate is the evaluation's (internal/app asksFor): the whole-host item
// "" is always asked, every other item by checks.Resolved.AsksForItem. So
// are metrics (backlog 3.88): one the check's parameters no longer switch
// on (http.body_match without body_contains) is not judged, so not listed,
// on any item, "" included — checks.Resolved.AsksForMetric over
// checks.CurrentLabels, the evaluation's own metric predicate. One the
// item's current state holds (backlog 3.74, 3.9b ruling: an exported
// pool's capacity, a sleeping disk's temperature; checks.Resolved.HeldOn)
// is listed: its stored state stands on the rule that judged it, and the
// host page shows it.
func toTuples(current []checks.Current, resolved map[string]checks.Resolved) []rules.Tuple {
	labels := checks.CurrentLabels(current)
	out := make([]rules.Tuple, 0, len(current))
	for _, c := range current {
		r, ok := resolved[c.CheckKey]
		if !ok {
			continue
		}
		if c.Item != "" && !r.AsksForItem(c.Item) {
			continue
		}
		itemLabels := labels.For(c)
		if !r.AsksForMetric(itemLabels, c.Metric) && r.HeldOn(itemLabels, c.Metric) == "" {
			continue
		}
		out = append(out, rules.Tuple{CheckKey: c.CheckKey, Item: c.Item, Metric: c.Metric})
	}
	return out
}

func toEffectiveDTO(e rules.Effective, paths map[uuid.UUID][]string) effectiveRuleDTO {
	shadowed := make([]ruleDTO, len(e.Shadowed))
	for i, r := range e.Shadowed {
		shadowed[i] = toRuleDTO(r)
	}
	dto := effectiveRuleDTO{
		CheckKey: e.Tuple.CheckKey, Item: e.Tuple.Item, Metric: e.Tuple.Metric,
		Severity: string(e.Severity), Winner: toRuleDTO(e.Winner), Shadowed: shadowed, Observed: e.Observed,
		Overrides: toGroupRuleRefs(e.Overrides, paths), Conflict: toGroupRuleRefs(e.Conflict, paths),
		SwitchedOffBy: toGroupRuleRefs(e.SwitchedOffBy, paths),
	}
	if e.Winner.Scope == rules.ScopeGroup && e.Winner.GroupID != nil {
		dto.OriginPath = paths[*e.Winner.GroupID]
	}
	return dto
}

// toGroupRuleRefs names group rules with their groups' paths; never nil.
func toGroupRuleRefs(rs []rules.Rule, paths map[uuid.UUID][]string) []groupRuleRefDTO {
	out := make([]groupRuleRefDTO, 0, len(rs))
	for _, r := range rs {
		ref := groupRuleRefDTO{RuleID: r.ID.String(), Name: r.Name, Expression: r.Source, ForSeconds: int(r.For / time.Second), Enabled: r.Enabled, GroupPath: []string{}}
		if r.GroupID != nil {
			ref.GroupID = r.GroupID.String()
			if p := paths[*r.GroupID]; p != nil {
				ref.GroupPath = p
			}
		}
		out = append(out, ref)
	}
	return out
}

// registerRuleEffectiveRoutes wires one host's effective view and a group
// rule's conflict answer.
func registerRuleEffectiveRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/effective-rules", func(ctx context.Context, in *checkIDInput) (*effectiveRulesOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		hostID, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		// The host itself, first: an id from another organization must read
		// as "no such host" rather than an empty effective set, exactly like
		// GET /hosts/{id}/checks (host_check_handlers.go).
		if _, err := deps.Hosts.GetHost(ctx, scope.OrgID, hostID); err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		all, err := deps.Rules.List(ctx, scope.OrgID, rules.Filter{})
		if err != nil {
			return nil, mapRulesErr(ctx, err, 0)
		}
		groups, err := deps.Checks.GroupsForHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		current, err := deps.Checks.CurrentForHost(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		set, err := deps.Checks.ResolveHostWithLocal(ctx, scope.OrgID, hostID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		resolved := map[string]checks.Resolved{}
		for _, c := range set.All() {
			resolved[c.Key] = c
		}
		paths, err := deps.Checks.GroupPaths(ctx, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		host := rules.HostContext{HostID: hostID, Groups: toGroupRanks(groups), Tuples: toTuples(current, resolved)}
		view := rules.ResolveView(all, host)
		out := &effectiveRulesOutput{}
		out.Body.Effective = make([]effectiveRuleDTO, 0, len(view.Effective))
		out.Body.SwitchedOff = make([]switchedOffDTO, 0, len(view.SwitchedOff))
		for _, o := range view.SwitchedOff {
			if o.Tuple.Vantage != "" {
				continue
			}
			out.Body.SwitchedOff = append(out.Body.SwitchedOff, switchedOffDTO{
				CheckKey: o.Tuple.CheckKey, Item: o.Tuple.Item, Metric: o.Tuple.Metric, Severity: string(o.Severity),
				By: toGroupRuleRefs(o.By, paths), Blocked: toGroupRuleRefs(o.Blocked, paths),
			})
		}
		for _, e := range view.Effective {
			// The view is the combined values' rules (backlog 3.77, R10): a
			// per-vantage item rule naming a vantage resolves onto that
			// vantage's tuple, which is no combined value and not an item
			// the host stopped reporting. Its verdict shows in the check's
			// probing-point table instead.
			if e.Tuple.Vantage != "" {
				continue
			}
			out.Body.Effective = append(out.Body.Effective, toEffectiveDTO(e, paths))
		}
		return out, nil
	})

	// The rule dialog's conflict answer (backlog 4.1b, plan R18): on
	// demand, because it resolves the rule on every host of its group.
	huma.Get(hapi, "/api/v1/orgs/{org}/rules/{id}/conflicts", func(ctx context.Context, in *checkIDInput) (*ruleConflictsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "rule id")
		if err != nil {
			return nil, err
		}
		conflicts, err := deps.Rules.Conflicts(ctx, scope.OrgID, id)
		if err != nil {
			if errors.Is(err, checks.ErrNotFound) {
				return nil, huma.Error404NotFound("not found")
			}
			return nil, mapRulesErr(ctx, err, 0)
		}
		paths, err := deps.Checks.GroupPaths(ctx, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		byID, err := hostsByID(ctx, deps, scope.OrgID)
		if err != nil {
			return nil, mapChecksErr(ctx, err)
		}
		out := &ruleConflictsOutput{}
		out.Body.Hosts = make([]ruleConflictHostDTO, 0, len(conflicts))
		for _, c := range conflicts {
			h, ok := byID[c.HostID]
			if !ok {
				continue
			}
			out.Body.Hosts = append(out.Body.Hosts, ruleConflictHostDTO{ID: c.HostID.String(), Name: h.Name, With: toGroupRuleRefs(c.With, paths)})
		}
		slices.SortFunc(out.Body.Hosts, func(a, b ruleConflictHostDTO) int { return strings.Compare(a.Name, b.Name) })
		return out, nil
	})
}
