package personalnotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

type burstKey struct {
	user  uuid.UUID
	event notifyprefs.Event
}

// writeItems stores ds as orgID's in-app items at now, folding bursts
// (plan R12): per person and event, an unread summary active within
// BurstWindow takes the new items as children; otherwise, when the unread
// single items of the window and the new ones reach BurstMin, a summary is
// created and they all move under it; otherwise they are single items.
func writeItems(ctx context.Context, q *gen.Queries, orgID uuid.UUID, ds []delivery, now time.Time, newID func() uuid.UUID) error {
	var order []burstKey
	groups := map[burstKey][]delivery{}
	for _, d := range ds {
		k := burstKey{d.user, d.event}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
	}
	since := now.Add(-BurstWindow)
	for _, k := range order {
		if err := writeGroup(ctx, q, orgID, k, groups[k], now, since, newID); err != nil {
			return err
		}
	}
	return nil
}

func writeGroup(ctx context.Context, q *gen.Queries, orgID uuid.UUID, k burstKey, ds []delivery, now, since time.Time, newID func() uuid.UUID) error {
	summary, err := q.OpenPersonalSummary(ctx, gen.OpenPersonalSummaryParams{UserID: k.user, OrgID: orgID, Event: string(k.event), Since: since})
	switch {
	case err == nil:
		if err := insertItems(ctx, q, orgID, k, ds, &summary, now, newID); err != nil {
			return err
		}
		return q.GrowPersonalSummary(ctx, gen.GrowPersonalSummaryParams{ID: summary, UserID: k.user, Added: int32(len(ds)), Now: now}) //nolint:gosec // bounded by the tick's batch
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("find an open summary: %w", err)
	}
	singles, err := q.RecentPersonalSingles(ctx, gen.RecentPersonalSinglesParams{UserID: k.user, OrgID: orgID, Event: string(k.event), Since: since})
	if err != nil {
		return fmt.Errorf("find recent items: %w", err)
	}
	if len(singles)+len(ds) < BurstMin {
		return insertItems(ctx, q, orgID, k, ds, nil, now, newID)
	}
	id := newID()
	if err := q.InsertPersonalSummary(ctx, gen.InsertPersonalSummaryParams{
		ID: id, OrgID: orgID, UserID: k.user, Event: string(k.event), Count: int32(len(singles) + len(ds)), Now: now, //nolint:gosec // bounded by the tick's batch
	}); err != nil {
		return fmt.Errorf("insert a summary: %w", err)
	}
	if len(singles) > 0 {
		if err := q.ReparentPersonalItems(ctx, gen.ReparentPersonalItemsParams{ParentID: db.NullUUIDUnlessNil(id), UserID: k.user, Ids: singles}); err != nil {
			return fmt.Errorf("move items under the summary: %w", err)
		}
	}
	return insertItems(ctx, q, orgID, k, ds, &id, now, newID)
}

func insertItems(ctx context.Context, q *gen.Queries, orgID uuid.UUID, k burstKey, ds []delivery, parent *uuid.UUID, now time.Time, newID func() uuid.UUID) error {
	ids := make([]uuid.UUID, len(ds))
	subjects := make([]string, len(ds))
	links := make([]string, len(ds))
	for i, d := range ds {
		ids[i] = newID()
		raw, err := json.Marshal(d.subject)
		if err != nil {
			return fmt.Errorf("encode an item: %w", err)
		}
		subjects[i], links[i] = string(raw), d.link
	}
	if err := q.InsertPersonalItems(ctx, gen.InsertPersonalItemsParams{
		Ids: ids, OrgID: orgID, UserID: k.user, Event: string(k.event), ParentID: db.NullUUID(parent),
		Subjects: subjects, Links: links, Now: now,
	}); err != nil {
		return fmt.Errorf("insert items: %w", err)
	}
	return nil
}
