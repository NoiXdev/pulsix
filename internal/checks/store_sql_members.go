package checks

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

func toGroupMember(r gen.MonitoringGroupHost) GroupMember {
	return GroupMember{OrgID: r.OrgID, GroupID: r.GroupID, HostID: r.HostID, Mode: MemberMode(r.Mode), UpdatedAt: r.UpdatedAt}
}

// ListGroupMembers implements Store: every manual entry of orgID's
// monitoring groups.
func (s *SQLStore) ListGroupMembers(ctx context.Context, orgID uuid.UUID) ([]GroupMember, error) {
	rows, err := s.q.ListMonitoringGroupHosts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list monitoring group members: %w", err)
	}
	out := make([]GroupMember, len(rows))
	for i, r := range rows {
		out[i] = toGroupMember(r)
	}
	return out, nil
}

// SetGroupMember implements Store. A group or host that is not the
// organization's violates a composite foreign key and is ErrNotFound.
//
// Two statements in one transaction: the conditional upsert, and — only
// when it wrote nothing because the host already has m.Mode — a read of
// the stored row. The read is a statement of its own so its snapshot is
// taken after the upsert waited on a concurrent writer of the same row: a
// double-clicked first add, or a flip committed meanwhile, then reads the
// row as it is stored now (backlog 4.1 fix round 2), never "no row" or the
// mode it had before. changed is true exactly when this call wrote.
func (s *SQLStore) SetGroupMember(ctx context.Context, m GroupMember) (GroupMember, bool, error) {
	tx, err := s.d.Begin(ctx)
	if err != nil {
		return GroupMember{}, false, fmt.Errorf("set monitoring group member: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // no-op once committed
	q := s.q.WithTx(tx)
	row, err := q.UpsertMonitoringGroupHost(ctx, gen.UpsertMonitoringGroupHostParams{
		OrgID: m.OrgID, GroupID: m.GroupID, HostID: m.HostID, Mode: string(m.Mode),
	})
	changed := true
	if errors.Is(err, pgx.ErrNoRows) {
		changed = false
		row, err = q.GetMonitoringGroupHost(ctx, gen.GetMonitoringGroupHostParams{OrgID: m.OrgID, GroupID: m.GroupID, HostID: m.HostID})
	}
	if err != nil {
		if db.IsForeignKeyViolation(err) || errors.Is(err, pgx.ErrNoRows) {
			return GroupMember{}, false, ErrNotFound
		}
		return GroupMember{}, false, fmt.Errorf("set monitoring group member: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return GroupMember{}, false, fmt.Errorf("set monitoring group member: %w", err)
	}
	return toGroupMember(row), changed, nil
}

// DeleteGroupMember implements Store; ErrNotFound when the host has no
// entry in the group.
func (s *SQLStore) DeleteGroupMember(ctx context.Context, orgID, groupID, hostID uuid.UUID) error {
	n, err := s.q.DeleteMonitoringGroupHost(ctx, gen.DeleteMonitoringGroupHostParams{OrgID: orgID, GroupID: groupID, HostID: hostID})
	if err != nil {
		return fmt.Errorf("delete monitoring group member: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
