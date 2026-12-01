package alerts

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/maintenance"
)

// GroupExpander is an optional second face of the GroupMembership port:
// a monitoring group's members now. WindowsForHosts expands an active
// monitoring-group window once through it instead of asking every host
// for its groups. Production's port (app.NewAlertRouteGroups) has it.
type GroupExpander interface {
	GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error)
}

// WindowsForHosts is WindowsFor for many hosts at once (status pages 5A-2
// R16): the windows active at now covering each host, through the same
// target resolution (organization, host, inventory group with its
// ancestors, the cluster the host is a node of, monitoring group). One
// statement reads every candidate; each window is evaluated once; an
// active monitoring-group window is resolved once per group through
// GroupExpander when the port has it, else per host as WindowsFor does.
// A host no window covers is absent. A window that cannot be evaluated is
// logged and covers nothing, as in WindowsFor.
func (s *SQLStore) WindowsForHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, now time.Time) (map[uuid.UUID][]maintenance.Occurrence, error) {
	out := make(map[uuid.UUID][]maintenance.Occurrence)
	if len(hostIDs) == 0 {
		return out, nil
	}
	rows, err := gen.New(s.d).ListMaintenanceWindowsForHosts(ctx, gen.ListMaintenanceWindowsForHostsParams{OrgID: orgID, HostIds: hostIDs, At: now})
	if err != nil {
		return nil, fmt.Errorf("list maintenance windows for hosts: %w", err)
	}
	type judged struct {
		occ    maintenance.Occurrence
		active bool
	}
	seen := map[uuid.UUID]judged{}
	judge := func(w gen.MaintenanceWindow) (maintenance.Occurrence, bool) {
		if j, ok := seen[w.ID]; ok {
			return j.occ, j.active
		}
		occ, active, err := occurrenceAt(w, now)
		if err != nil {
			slog.ErrorContext(ctx, "maintenance window cannot be evaluated and is suppressing nothing",
				"window", w.ID, "org", orgID, "err", err)
			active = false
		}
		seen[w.ID] = judged{occ: occ, active: active}
		return occ, active
	}
	add := func(h uuid.UUID, occ maintenance.Occurrence) {
		if !slices.ContainsFunc(out[h], func(o maintenance.Occurrence) bool { return o.WindowID == occ.WindowID }) {
			out[h] = append(out[h], occ)
		}
	}
	var groupWindows []gen.MaintenanceWindow
	for _, r := range rows {
		w := r.MaintenanceWindow
		occ, active := judge(w)
		if !active {
			continue
		}
		switch maintenance.TargetKind(w.TargetKind) {
		case maintenance.TargetOrg:
			for _, h := range hostIDs {
				add(h, occ)
			}
		case maintenance.TargetMonitoringGroup:
			groupWindows = append(groupWindows, w)
		default:
			add(r.TargetHostID, occ)
		}
	}
	if len(groupWindows) == 0 {
		return out, nil
	}
	members, err := s.groupMembersOf(ctx, orgID, groupWindows, hostIDs)
	if err != nil {
		return nil, err
	}
	for _, w := range groupWindows {
		occ, _ := judge(w)
		for _, h := range members[uuid.UUID(w.MonitoringGroupID.Bytes)] {
			add(h, occ)
		}
	}
	return out, nil
}

// groupMembersOf answers which of hostIDs each window's monitoring group
// holds now: one expansion per group through GroupExpander, or without it
// one GroupsForHost per host. Without a membership port a monitoring-group
// window covers nothing and is logged, as in targetWindows.
func (s *SQLStore) groupMembersOf(ctx context.Context, orgID uuid.UUID, windows []gen.MaintenanceWindow, hostIDs []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	out := map[uuid.UUID][]uuid.UUID{}
	if s.groups == nil {
		for _, w := range windows {
			slog.ErrorContext(ctx, "monitoring-group window cannot be resolved and is suppressing nothing", "window", w.ID, "org", orgID)
		}
		return out, nil
	}
	wanted := map[uuid.UUID]bool{}
	for _, w := range windows {
		if w.MonitoringGroupID.Valid {
			wanted[uuid.UUID(w.MonitoringGroupID.Bytes)] = true
		}
	}
	asked := map[uuid.UUID]bool{}
	for _, h := range hostIDs {
		asked[h] = true
	}
	if ex, ok := s.groups.(GroupExpander); ok {
		for g := range wanted {
			m, err := ex.GroupMembers(ctx, orgID, g)
			if err != nil {
				return nil, fmt.Errorf("members of monitoring group %s: %w", g, err)
			}
			for _, h := range m {
				if asked[h] {
					out[g] = append(out[g], h)
				}
			}
		}
		return out, nil
	}
	for h := range asked {
		groups, err := s.groups.GroupsForHost(ctx, orgID, h)
		if err != nil {
			return nil, fmt.Errorf("monitoring groups of host %s: %w", h, err)
		}
		for _, g := range groups {
			if wanted[g] {
				out[g] = append(out[g], h)
			}
		}
	}
	return out, nil
}
