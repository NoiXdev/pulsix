package statuspages

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// RollupComponents implements RollupStore. It runs unscoped, across
// organizations.
func (s *SQLStore) RollupComponents(ctx context.Context) ([]RollupComponent, error) {
	rows, err := s.q.ListStatusRollupComponents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list status components for the roll-up: %w", err)
	}
	out := make([]RollupComponent, len(rows))
	for i, r := range rows {
		t := Target{Kind: TargetKind(r.TargetKind), HostID: db.UUIDOrNil(r.HostID), GroupID: db.UUIDOrNil(r.GroupID), Item: r.Item}
		if r.CheckKey != nil {
			t.CheckKey = *r.CheckKey
		}
		out[i] = RollupComponent{
			Component: Component{ID: r.ID, OrgID: r.OrgID, PageID: r.PageID, Target: t, CreatedAt: r.CreatedAt},
			Timezone:  r.Timezone,
		}
	}
	return out, nil
}

// Now implements RollupStore: the database's transaction time.
func (s *SQLStore) Now(ctx context.Context) (time.Time, error) {
	now, err := s.q.StatusRollupNow(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("read the database clock: %w", err)
	}
	return now, nil
}

// LastRolledUp implements RollupStore.
func (s *SQLStore) LastRolledUp(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	out := make(map[uuid.UUID]time.Time, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListStatusComponentLastAt(ctx, gen.ListStatusComponentLastAtParams{OrgID: orgID, ComponentIds: ids})
	if err != nil {
		return nil, fmt.Errorf("read the roll-up's last instants: %w", err)
	}
	for _, r := range rows {
		out[r.ComponentID] = r.LastAt
	}
	return out, nil
}

// AddSeconds implements RollupStore: one statement in a write transaction
// of its own, scoped to the organization.
func (s *SQLStore) AddSeconds(ctx context.Context, orgID uuid.UUID, adds []DayAdd) error {
	p := gen.AddStatusComponentSecondsParams{OrgID: orgID}
	for _, a := range adds {
		p.ComponentIds = append(p.ComponentIds, a.ComponentID)
		p.Days = append(p.Days, dateOf(a.Day))
		p.Ok = append(p.Ok, int32(a.Seconds.OK))                //nolint:gosec // at most RollupMaxStep
		p.Warn = append(p.Warn, int32(a.Seconds.Warn))          //nolint:gosec // at most RollupMaxStep
		p.Crit = append(p.Crit, int32(a.Seconds.Crit))          //nolint:gosec // at most RollupMaxStep
		p.Nodata = append(p.Nodata, int32(a.Seconds.NoData))    //nolint:gosec // at most RollupMaxStep
		p.Maint = append(p.Maint, int32(a.Seconds.Maintenance)) //nolint:gosec // at most RollupMaxStep
		p.LastAt = append(p.LastAt, a.LastAt)
		p.PrevAt = append(p.PrevAt, a.PrevAt)
	}
	return s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.q.AddStatusComponentSeconds(ctx, p); err != nil {
			return fmt.Errorf("add status component seconds: %w", err)
		}
		return nil
	})
}

// PruneDays implements RollupStore. It runs unscoped, across
// organizations.
func (s *SQLStore) PruneDays(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.q.DeleteOldStatusComponentDays(ctx, dateOf(before))
	if err != nil {
		return 0, fmt.Errorf("delete old status component days: %w", err)
	}
	return n, nil
}
