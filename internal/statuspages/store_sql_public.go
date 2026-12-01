package statuspages

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// PublishedPage implements Store. It runs unscoped: the slug is unique
// across the installation, and the page's organization is what it finds.
func (s *SQLStore) PublishedPage(ctx context.Context, slug string) (Page, error) {
	r, err := s.q.GetPublishedStatusPageBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("find published status page: %w", err)
	}
	return pageFrom(r.StatusPage, 0, r.LogoHash), nil
}

// ComponentDays implements Store.
func (s *SQLStore) ComponentDays(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID, from time.Time) (map[uuid.UUID]map[string]DaySeconds, error) {
	out := make(map[uuid.UUID]map[string]DaySeconds, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.ListStatusComponentDays(ctx, gen.ListStatusComponentDaysParams{OrgID: orgID, ComponentIds: ids, FromDay: dateOf(from)})
	if err != nil {
		return nil, fmt.Errorf("list status component days: %w", err)
	}
	for _, r := range rows {
		if out[r.ComponentID] == nil {
			out[r.ComponentID] = map[string]DaySeconds{}
		}
		out[r.ComponentID][r.Day.Time.Format(time.DateOnly)] = DaySeconds{
			OK: int(r.OkSeconds), Warn: int(r.WarnSeconds), Crit: int(r.CritSeconds),
			NoData: int(r.NodataSeconds), Maintenance: int(r.MaintenanceSeconds),
		}
	}
	return out, nil
}

// dateOf is t's calendar day, as written in t's own location.
func dateOf(t time.Time) pgtype.Date {
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), Valid: true}
}
