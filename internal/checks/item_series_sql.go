package checks

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// bucketSeconds is SeriesForHost's bucket width, so both charts share a grid.
func (q ItemsQuery) bucketSeconds() float64 {
	return q.To.Sub(q.From).Seconds() / float64(q.Buckets)
}

// ItemsOverlayForHost runs ItemsOverlayForHost (checks.sql) and groups its
// rows, already ordered by peak, item and bucket, into one series per item.
func (s *SQLStore) ItemsOverlayForHost(ctx context.Context, orgID, hostID uuid.UUID, q ItemsQuery) (ItemsOverlay, error) {
	rows, err := s.q.ItemsOverlayForHost(ctx, gen.ItemsOverlayForHostParams{
		BucketSeconds: q.bucketSeconds(), OrgID: orgID, HostID: hostID,
		CheckKey: q.CheckKey, Metric: q.Metric, FromAt: q.From, ToAt: q.To,
		MaxItems: int32(min(q.Limit, MaxOverlayItems)), //nolint:gosec // bounded by MaxOverlayItems
	})
	if err != nil {
		return ItemsOverlay{}, fmt.Errorf("items overlay for host: %w", err)
	}
	out := ItemsOverlay{Series: []ItemSeries{}}
	for _, r := range rows {
		out.TotalItems = int(r.TotalItems)
		if n := len(out.Series); n == 0 || out.Series[n-1].Item != r.Item {
			out.Series = append(out.Series, ItemSeries{Item: r.Item, Peak: r.Peak})
		}
		last := &out.Series[len(out.Series)-1]
		last.Points = append(last.Points, Point{At: r.Bucket, Value: r.Value})
	}
	return out, nil
}

// ItemsAggregateForHost runs ItemsAggregateForHost (checks.sql).
func (s *SQLStore) ItemsAggregateForHost(ctx context.Context, orgID, hostID uuid.UUID, q ItemsQuery) (ItemsAggregate, error) {
	rows, err := s.q.ItemsAggregateForHost(ctx, gen.ItemsAggregateForHostParams{
		Agg: string(q.Agg), BucketSeconds: q.bucketSeconds(), OrgID: orgID, HostID: hostID,
		CheckKey: q.CheckKey, Metric: q.Metric, FromAt: q.From, ToAt: q.To,
	})
	if err != nil {
		return ItemsAggregate{}, fmt.Errorf("items aggregate for host: %w", err)
	}
	out := ItemsAggregate{Points: make([]Point, len(rows))}
	for i, r := range rows {
		out.TotalItems = int(r.TotalItems)
		out.Points[i] = Point{At: r.Bucket, Value: r.Value}
	}
	return out, nil
}
