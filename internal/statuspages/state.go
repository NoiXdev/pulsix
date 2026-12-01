package statuspages

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// State is what a component shows on the public page (spec "State of a
// component").
type State string

const (
	StateOperational State = "operational"
	StateDegraded    State = "degraded"
	StateOutage      State = "outage"
	StateNoData      State = "no_data"
	StateMaintenance State = "maintenance"
)

// HostState is one host as the state function reads it: whether it is a
// server (only servers count, plan R8) and its evaluated roll-up state
// ("ok", "warn", "crit", "unknown", or "" when it has none).
type HostState struct {
	Server bool
	State  string
}

// CheckTuple is one evaluated tuple of a check on a host.
type CheckTuple struct {
	HostID   uuid.UUID
	CheckKey string
	Item     string
	State    string
}

// StateReader reads the evaluated states the rule engine already stored;
// nothing new is measured.
type StateReader interface {
	// HostStates answers for the hosts of the organization among ids; a
	// host that does not exist is absent.
	HostStates(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]HostState, error)
	// CheckStates lists every tuple of the given check keys on the given
	// hosts.
	CheckStates(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, checkKeys []string) ([]CheckTuple, error)
}

// GroupMembers expands a monitoring group into its hosts now (selector
// matches + added − excluded, backlog 4.1). ErrNotFound for a group that
// no longer exists.
type GroupMembers interface {
	GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error)
}

// MaintenanceCover answers which of the hosts an active maintenance window
// covers at an instant (plan R10).
type MaintenanceCover interface {
	HostsUnderMaintenance(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, at time.Time) (map[uuid.UUID]bool, error)
}

// Evaluator is the state function: the admin preview, the public page and
// the history roll-up all ask it, so badge, preview and history never
// disagree.
type Evaluator struct {
	states StateReader
	groups GroupMembers
	maint  MaintenanceCover
}

// NewEvaluator wires the state function.
func NewEvaluator(states StateReader, groups GroupMembers, maint MaintenanceCover) *Evaluator {
	return &Evaluator{states: states, groups: groups, maint: maint}
}

// States returns the public state of each component at the instant at,
// keyed by component id (plan R9). Every component of cs gets an answer.
// It reads each host, group and maintenance window once however many
// components share it.
func (e *Evaluator) States(ctx context.Context, orgID uuid.UUID, cs []Component, at time.Time) (map[uuid.UUID]State, error) {
	out := make(map[uuid.UUID]State, len(cs))
	if len(cs) == 0 {
		return out, nil
	}
	hostSet := map[uuid.UUID]struct{}{}
	members := map[uuid.UUID][]uuid.UUID{}
	var checkHosts []uuid.UUID
	var checkKeys []string
	for _, c := range cs {
		switch c.Target.Kind {
		case TargetHost:
			hostSet[c.Target.HostID] = struct{}{}
		case TargetCheck:
			hostSet[c.Target.HostID] = struct{}{}
			checkHosts = append(checkHosts, c.Target.HostID)
			checkKeys = append(checkKeys, c.Target.CheckKey)
		case TargetGroup:
			if _, done := members[c.Target.GroupID]; done {
				continue
			}
			m, err := e.groups.GroupMembers(ctx, orgID, c.Target.GroupID)
			if errors.Is(err, ErrNotFound) {
				m = nil
			} else if err != nil {
				return nil, fmt.Errorf("expand monitoring group %s: %w", c.Target.GroupID, err)
			}
			members[c.Target.GroupID] = m
			for _, h := range m {
				hostSet[h] = struct{}{}
			}
		}
	}
	hostIDs := make([]uuid.UUID, 0, len(hostSet))
	for h := range hostSet {
		hostIDs = append(hostIDs, h)
	}
	hosts, err := e.states.HostStates(ctx, orgID, hostIDs)
	if err != nil {
		return nil, fmt.Errorf("read host states: %w", err)
	}
	var servers []uuid.UUID
	for id, h := range hosts {
		if h.Server {
			servers = append(servers, id)
		}
	}
	covered := map[uuid.UUID]bool{}
	if len(servers) > 0 {
		if covered, err = e.maint.HostsUnderMaintenance(ctx, orgID, servers, at); err != nil {
			return nil, fmt.Errorf("read maintenance: %w", err)
		}
	}
	var tuples []CheckTuple
	if len(checkHosts) > 0 {
		if tuples, err = e.states.CheckStates(ctx, orgID, uniq(checkHosts), uniq(checkKeys)); err != nil {
			return nil, fmt.Errorf("read check states: %w", err)
		}
	}
	for _, c := range cs {
		out[c.ID] = componentState(c.Target, hosts, covered, members, tuples)
	}
	return out, nil
}

// componentState is plan R9 for one component.
//
// "unknown" aggregates differently on purpose (plan R25): a check takes
// the rule engine's roll-up order (crit > warn > unknown > ok), so a check
// with one ok and one unknown tuple shows No data, exactly as the host
// roll-up built from the same tuples would; a group skips members without
// data, as the page banner does, so a group of an ok and an unknown server
// shows Operational while that unknown server, shown on its own, reads No
// data. A group is a summary of what is known; a host or check is one
// subject whose state is not known.
func componentState(t Target, hosts map[uuid.UUID]HostState, covered map[uuid.UUID]bool, members map[uuid.UUID][]uuid.UUID, tuples []CheckTuple) State {
	switch t.Kind {
	case TargetHost, TargetCheck:
		h, ok := hosts[t.HostID]
		if !ok || !h.Server {
			return StateNoData
		}
		if covered[t.HostID] {
			return StateMaintenance
		}
		if t.Kind == TargetHost {
			return fromEvaluated(h.State)
		}
		worst, seen := rules.StateOK, false
		for _, tu := range tuples {
			if tu.HostID != t.HostID || tu.CheckKey != t.CheckKey || (t.Item != "" && tu.Item != t.Item) {
				continue
			}
			worst, seen = rules.Worse(worst, rules.State(tu.State)), true
		}
		if !seen {
			return StateNoData
		}
		return fromEvaluated(string(worst))
	case TargetGroup:
		servers, underMaint := 0, 0
		worst := StateNoData
		for _, id := range members[t.GroupID] {
			h, ok := hosts[id]
			if !ok || !h.Server {
				continue
			}
			servers++
			if covered[id] {
				underMaint++
				continue
			}
			if s := fromEvaluated(h.State); rank(s) > rank(worst) {
				worst = s
			}
		}
		if servers > 0 && underMaint == servers {
			return StateMaintenance
		}
		return worst
	}
	return StateNoData
}

// fromEvaluated maps an evaluated state to its public label.
func fromEvaluated(s string) State {
	switch rules.State(s) {
	case rules.StateOK:
		return StateOperational
	case rules.StateWarn:
		return StateDegraded
	case rules.StateCrit:
		return StateOutage
	}
	return StateNoData
}

// rank orders public states for the banner and a group's worst member:
// outage > degraded > maintenance > operational, and no data below all,
// so it never darkens anything.
func rank(s State) int {
	switch s {
	case StateOutage:
		return 4
	case StateDegraded:
		return 3
	case StateMaintenance:
		return 2
	case StateOperational:
		return 1
	}
	return 0
}

// Overall is the page's banner: the worst of its components' states, no
// data ignored; a page with nothing but no data shows no data.
func Overall(states []State) State {
	worst := StateNoData
	for _, s := range states {
		if rank(s) > rank(worst) {
			worst = s
		}
	}
	return worst
}

func uniq[T comparable](in []T) []T {
	seen := make(map[T]struct{}, len(in))
	out := make([]T, 0, len(in))
	for _, v := range in {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}
