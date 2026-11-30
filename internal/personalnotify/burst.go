package personalnotify

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

type burstKey struct {
	user  uuid.UUID
	event notifyprefs.Event
}

// itemRows is a bulk insert's columns.
type itemRows struct {
	ids, users, parents []uuid.UUID
	events              []string
	summaries           []bool
	counts              []int32
	subjects, links     []string
}

func (r *itemRows) add(id, user, parent uuid.UUID, event notifyprefs.Event, summary bool, count int, subject, link string) {
	r.ids, r.users, r.parents = append(r.ids, id), append(r.users, user), append(r.parents, parent)
	r.events, r.summaries = append(r.events, string(event)), append(r.summaries, summary)
	r.counts = append(r.counts, int32(count)) //nolint:gosec // bounded by the pass's batch
	r.subjects, r.links = append(r.subjects, subject), append(r.links, link)
}

func (r *itemRows) insert(ctx context.Context, q *gen.Queries, orgID uuid.UUID, now time.Time) error {
	if len(r.ids) == 0 {
		return nil
	}
	return q.InsertPersonalItems(ctx, gen.InsertPersonalItemsParams{
		Ids: r.ids, OrgID: orgID, UserIds: r.users, Events: r.events, ParentIds: r.parents,
		Summaries: r.summaries, Counts: r.counts, Subjects: r.subjects, Links: r.links, Now: now,
	})
}

// foldable reports whether items of e fold into a burst summary. Device
// notices never do: each already counts the devices of up to 15 minutes
// (fix round 1, F3), so a summary would count notices, not devices.
func foldable(e notifyprefs.Event) bool { return e != notifyprefs.EventDeviceWaiting }

// writeItems stores ds as orgID's in-app items at now, folding bursts
// (plan R12): per person and event, an unread summary active within
// BurstWindow takes the new items as children; otherwise, when the unread
// single items of the window and the new ones reach BurstMin, a summary is
// created and they all move under it; otherwise they are single items.
//
// It costs a fixed number of statements whatever the number of recipients
// (fix round 1, F5): the open summaries and recent singles of every
// recipient are read in one statement each, the decisions are made here,
// and summaries, items, moves and growth are written in one each.
func writeItems(ctx context.Context, q *gen.Queries, orgID uuid.UUID, ds []delivery, now time.Time, newID func() uuid.UUID) error {
	if len(ds) == 0 {
		return nil
	}
	var order []burstKey
	groups := map[burstKey][]delivery{}
	var users []uuid.UUID
	seenUser := map[uuid.UUID]bool{}
	for _, d := range ds {
		k := burstKey{d.user, d.event}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
		if !seenUser[d.user] {
			seenUser[d.user] = true
			users = append(users, d.user)
		}
	}
	since := now.Add(-BurstWindow)
	open, err := q.OpenPersonalSummaries(ctx, gen.OpenPersonalSummariesParams{OrgID: orgID, UserIds: users, Since: since})
	if err != nil {
		return fmt.Errorf("find open summaries: %w", err)
	}
	summaryOf := map[burstKey]uuid.UUID{}
	for _, r := range open {
		summaryOf[burstKey{r.UserID, notifyprefs.Event(r.Event)}] = r.ID
	}
	recent, err := q.RecentPersonalSingles(ctx, gen.RecentPersonalSinglesParams{OrgID: orgID, UserIds: users, Since: since})
	if err != nil {
		return fmt.Errorf("find recent items: %w", err)
	}
	singlesOf := map[burstKey][]uuid.UUID{}
	for _, r := range recent {
		k := burstKey{r.UserID, notifyprefs.Event(r.Event)}
		singlesOf[k] = append(singlesOf[k], r.ID)
	}

	var summaries, items itemRows
	var moveIDs, moveTo, growIDs []uuid.UUID
	var growBy []int32
	for _, k := range order {
		news := groups[k]
		parent := uuid.Nil
		switch {
		case !foldable(k.event):
		case summaryOf[k] != uuid.Nil:
			parent = summaryOf[k]
			growIDs, growBy = append(growIDs, parent), append(growBy, int32(len(news))) //nolint:gosec // bounded by the pass's batch
		case len(singlesOf[k])+len(news) >= BurstMin:
			parent = newID()
			summaries.add(parent, k.user, uuid.Nil, k.event, true, len(singlesOf[k])+len(news), "{}", "")
			for _, id := range singlesOf[k] {
				moveIDs, moveTo = append(moveIDs, id), append(moveTo, parent)
			}
		}
		for _, d := range news {
			raw, err := json.Marshal(d.subject)
			if err != nil {
				return fmt.Errorf("encode an item: %w", err)
			}
			items.add(newID(), d.user, parent, d.event, false, 1, string(raw), d.link)
		}
	}
	if err := summaries.insert(ctx, q, orgID, now); err != nil {
		return fmt.Errorf("insert summaries: %w", err)
	}
	if len(moveIDs) > 0 {
		if err := q.ReparentPersonalItems(ctx, gen.ReparentPersonalItemsParams{OrgID: orgID, Ids: moveIDs, ParentIds: moveTo}); err != nil {
			return fmt.Errorf("move items under their summary: %w", err)
		}
	}
	if len(growIDs) > 0 {
		if err := q.GrowPersonalSummaries(ctx, gen.GrowPersonalSummariesParams{OrgID: orgID, Ids: growIDs, Added: growBy, Now: now}); err != nil {
			return fmt.Errorf("grow summaries: %w", err)
		}
	}
	if err := items.insert(ctx, q, orgID, now); err != nil {
		return fmt.Errorf("insert items: %w", err)
	}
	return nil
}
