package rules

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// GroupHosts is the membership port the conflict answer needs (backlog
// 4.1b, plan R18): a group's hosts (its descendants' included) and the
// groups one host is in, ranked. internal/app adapts checks.Service.
type GroupHosts interface {
	GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error)
	GroupRanksForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]GroupRank, error)
}

// WithGroupHosts wires the port Conflicts reads; without it Conflicts
// fails.
func WithGroupHosts(g GroupHosts) Option { return func(s *Service) { s.groupHosts = g } }

// HostConflict is one host where a group rule is in a conflict: With are
// the tied rules, the winner first.
type HostConflict struct {
	HostID uuid.UUID
	With   []Rule
}

// Conflicts lists the hosts of a group rule's group where the rule ties on
// priority with a different rule of another group, so the older group won
// only by the fallback (spec "GUI", the rule dialog). It resolves the
// rule's own metric and severity on each member host, the way the host's
// effective view does, without asking which tuples the host reports: a
// conflict is a property of the groups, not of an item. A rule that is not
// group-scoped has none. ErrNotFound for an unknown rule.
func (s *Service) Conflicts(ctx context.Context, orgID, ruleID uuid.UUID) ([]HostConflict, error) {
	if s.groupHosts == nil {
		return nil, errors.New("rules: conflicts: service was built without WithGroupHosts")
	}
	rule, err := s.store.Get(ctx, orgID, ruleID)
	if err != nil {
		return nil, err
	}
	out := []HostConflict{}
	if rule.Scope != ScopeGroup || rule.GroupID == nil {
		return out, nil
	}
	all, err := s.store.List(ctx, orgID, Filter{})
	if err != nil {
		return nil, fmt.Errorf("conflicts: list rules: %w", err)
	}
	hosts, err := s.groupHosts.GroupMembers(ctx, orgID, *rule.GroupID)
	if err != nil {
		return nil, fmt.Errorf("conflicts: group members: %w", err)
	}
	tuple := Tuple{CheckKey: rule.CheckKey, Metric: rule.Metric}
	if rule.PerVantage {
		// One vantage tuple stands for all of them: the rule's own, or one
		// no rule names.
		tuple.Vantage = rule.Vantage
		if tuple.Vantage == "" {
			tuple.Vantage = "\x00any"
		}
	}
	for _, h := range hosts {
		ranks, err := s.groupHosts.GroupRanksForHost(ctx, orgID, h)
		if err != nil {
			return nil, fmt.Errorf("conflicts: groups of host %s: %w", h, err)
		}
		for _, e := range Resolve(all, HostContext{HostID: h, Groups: ranks, Tuples: []Tuple{tuple}}) {
			if e.Severity == rule.Severity && slices.ContainsFunc(e.Conflict, func(r Rule) bool { return r.ID == rule.ID }) {
				out = append(out, HostConflict{HostID: h, With: e.Conflict})
			}
		}
	}
	return out, nil
}
