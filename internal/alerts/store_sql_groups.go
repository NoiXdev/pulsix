// Monitoring-group windows (backlog 4.13): a maintenance or silence window
// on a monitoring group covers the group's hosts (selector matches + added
// − excluded, backlog 4.1) when the alert is judged. Membership is not
// something the window query can evaluate, so the query returns such windows as
// candidates and this file keeps the ones whose group the target's host is
// in, asked through GroupMembership at most once per lookup and only when
// a candidate exists.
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

// GroupMembership answers which monitoring groups a host is in right now:
// the groups it is a host of (selector matches + added − excluded, backlog
// 4.1), unmonitored hosts included (the
// same membership alert routes use, backlog 4.30). Production wires
// checks.Service.GroupsForHost, which reads the resolve-generation cache.
type GroupMembership interface {
	GroupsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]uuid.UUID, error)
}

// SetMonitoringGroups wires the membership port. Without it a
// monitoring-group window suppresses nothing and each lookup that meets
// one logs it. Call it before the store is shared: it is not synchronised.
func (s *SQLStore) SetMonitoringGroups(g GroupMembership) { s.groups = g }

// targetWindows is the window query for t over [from, to] with its
// monitoring-group candidates decided: kept when the target's host is in
// the group now, dropped otherwise. A membership error fails the lookup —
// read as "in no group" it would page through a silence.
//
// inRange is the caller's own question of a row (active at the instant,
// or a stretch ended in the range): a candidate it answers no for is
// dropped before membership is asked, so a recurring window between its
// stretches costs no lookup (fix round 1, finding 4). It answers yes for
// a row it cannot evaluate, which the caller then logs.
func (s *SQLStore) targetWindows(ctx context.Context, orgID uuid.UUID, t MuteTarget, from, to time.Time, inRange func(gen.MaintenanceWindow) bool) ([]gen.MaintenanceWindow, error) {
	rows, err := gen.New(s.d).ListMaintenanceWindowsForTarget(ctx, windowParams(orgID, t, from, to))
	if err != nil {
		return nil, fmt.Errorf("list maintenance windows for host: %w", err)
	}
	out := make([]gen.MaintenanceWindow, 0, len(rows))
	var groups []uuid.UUID
	resolved := false
	for _, r := range rows {
		w := r.MaintenanceWindow
		if maintenance.TargetKind(w.TargetKind) != maintenance.TargetMonitoringGroup {
			out = append(out, w)
			continue
		}
		if !inRange(w) {
			continue
		}
		if s.groups == nil {
			slog.ErrorContext(ctx, "monitoring-group window cannot be resolved and is suppressing nothing",
				"window", w.ID, "org", orgID, "host", r.TargetHostID)
			continue
		}
		if !resolved {
			if groups, err = s.groups.GroupsForHost(ctx, orgID, r.TargetHostID); err != nil {
				return nil, fmt.Errorf("monitoring groups of host %s: %w", r.TargetHostID, err)
			}
			resolved = true
		}
		if w.MonitoringGroupID.Valid && slices.Contains(groups, uuid.UUID(w.MonitoringGroupID.Bytes)) {
			out = append(out, w)
		}
	}
	return out, nil
}
