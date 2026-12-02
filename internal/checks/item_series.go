package checks

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checkplugins"
)

// MaxOverlayItems bounds how many items one all-items overlay may draw.
const MaxOverlayItems = 50

// ItemsQuery asks for one metric across every named item of a host's
// check (backlog 3.164), over [From, To) on SeriesForHost's grid of
// Buckets buckets. Limit is the overlay's top N; Agg the aggregate's fold.
type ItemsQuery struct {
	CheckKey string
	Metric   string
	From, To time.Time
	Buckets  int
	Limit    int
	Agg      checkplugins.Aggregate
}

// ItemSeries is one item's bucketed series in an overlay, with its peak:
// the highest bucket average in the window.
type ItemSeries struct {
	Item   string
	Peak   float64
	Points []Point
}

// ItemsOverlay is the top Limit items by peak, highest first (ties by
// name), and how many items had data in the window.
type ItemsOverlay struct {
	Series     []ItemSeries
	TotalItems int
}

// ItemsAggregate is one line folded across the items per bucket, and how
// many items had data in the window.
type ItemsAggregate struct {
	Points     []Point
	TotalItems int
}

func (q ItemsQuery) validate() error {
	if q.Buckets < 1 {
		return fmt.Errorf("%w: buckets must be at least 1", ErrInvalidInput)
	}
	if !q.To.After(q.From) {
		return fmt.Errorf("%w: to must be after from", ErrInvalidInput)
	}
	return nil
}

// ItemsOverlayForHost returns q.Metric's series per named item of hostID's
// check q.CheckKey: the q.Limit items with the highest peak.
func (s *Service) ItemsOverlayForHost(ctx context.Context, orgID, hostID uuid.UUID, q ItemsQuery) (ItemsOverlay, error) {
	if err := q.validate(); err != nil {
		return ItemsOverlay{}, err
	}
	if q.Limit < 1 || q.Limit > MaxOverlayItems {
		return ItemsOverlay{}, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidInput, MaxOverlayItems)
	}
	return s.store.ItemsOverlayForHost(ctx, orgID, hostID, q)
}

// ItemsAggregateForHost returns q.Metric folded across the named items of
// hostID's check q.CheckKey with q.Agg: each item averaged within a
// bucket first, then folded across the items present in it.
func (s *Service) ItemsAggregateForHost(ctx context.Context, orgID, hostID uuid.UUID, q ItemsQuery) (ItemsAggregate, error) {
	if err := q.validate(); err != nil {
		return ItemsAggregate{}, err
	}
	if _, ok := checkplugins.ParseAggregate(string(q.Agg)); !ok {
		return ItemsAggregate{}, fmt.Errorf("%w: agg must be sum, avg, min or max", ErrInvalidInput)
	}
	return s.store.ItemsAggregateForHost(ctx, orgID, hostID, q)
}
