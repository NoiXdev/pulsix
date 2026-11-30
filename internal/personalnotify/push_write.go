package personalnotify

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// browsersOf is every browser of users, by person (4.44c R7): the pass
// queues a push per browser, and a person without one gets none.
func browsersOf(ctx context.Context, q *gen.Queries, users []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	out := map[uuid.UUID][]uuid.UUID{}
	if len(users) == 0 {
		return out, nil
	}
	rows, err := q.ListPushSubscriptionsForUsers(ctx, users)
	if err != nil {
		return nil, fmt.Errorf("read the recipients' browsers: %w", err)
	}
	for _, r := range rows {
		out[r.UserID] = append(out[r.UserID], r.ID)
	}
	return out, nil
}

// pushKey is a push burst's key: one browser and one event.
type pushKey struct {
	browser uuid.UUID
	event   notifyprefs.Event
}

// pushRows is a bulk insert's columns.
type pushRows struct {
	ids, users, browsers, hosts []uuid.UUID
	events, subjects, links     []string
	summaries                   []bool
	counts                      []int32
	notBefore                   []time.Time
}

func (r *pushRows) add(id, browser uuid.UUID, d delivery, summary bool, count int, notBefore time.Time) error {
	raw, err := json.Marshal(d.subject)
	if err != nil {
		return fmt.Errorf("encode a push: %w", err)
	}
	r.ids, r.users, r.browsers, r.hosts = append(r.ids, id), append(r.users, d.user), append(r.browsers, browser), append(r.hosts, d.host)
	r.events, r.subjects, r.links = append(r.events, string(d.event)), append(r.subjects, string(raw)), append(r.links, d.link)
	r.summaries, r.counts = append(r.summaries, summary), append(r.counts, int32(count)) //nolint:gosec // bounded by the pass's batch
	r.notBefore = append(r.notBefore, notBefore)
	return nil
}

// writePushes queues ds as orgID's personal pushes, one per browser of the
// delivery's person (browsers), with 4.44b R5's burst rule per browser and
// event: the new notices join the key's pending summary while nobody has
// claimed it; otherwise, when a push of the key was due within
// BurstWindow, they start a pending summary due one window after it;
// otherwise they go at once. Device notices never fold. Like writeMails it
// costs a fixed number of statements, on the database's clock.
func writePushes(ctx context.Context, q *gen.Queries, orgID uuid.UUID, ds []delivery, browsers map[uuid.UUID][]uuid.UUID, newID func() uuid.UUID) error {
	var order []pushKey
	groups := map[pushKey][]delivery{}
	for _, d := range ds {
		for _, b := range browsers[d.user] {
			k := pushKey{b, d.event}
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			groups[k] = append(groups[k], d)
		}
	}
	if len(order) == 0 {
		return nil
	}
	var gBrowsers []uuid.UUID
	var gEvents []string
	var gAdded []int32
	for _, k := range order {
		if foldable(k.event) {
			gBrowsers, gEvents = append(gBrowsers, k.browser), append(gEvents, string(k.event))
			gAdded = append(gAdded, int32(len(groups[k]))) //nolint:gosec // bounded by the pass's batch
		}
	}
	grown := map[pushKey]bool{}
	latest := map[pushKey]time.Time{}
	if len(gBrowsers) > 0 {
		rows, err := q.GrowPendingPersonalPushes(ctx, gen.GrowPendingPersonalPushesParams{OrgID: orgID, SubscriptionIds: gBrowsers, Events: gEvents, Added: gAdded})
		if err != nil {
			return fmt.Errorf("grow pending push summaries: %w", err)
		}
		for _, r := range rows {
			grown[pushKey{r.SubscriptionID, notifyprefs.Event(r.Event)}] = true
		}
		due, err := q.LatestPersonalPushDue(ctx, gen.LatestPersonalPushDueParams{
			OrgID: orgID, SubscriptionIds: gBrowsers, BurstWindow: pgtype.Interval{Microseconds: BurstWindow.Microseconds(), Valid: true},
		})
		if err != nil {
			return fmt.Errorf("find recent pushes: %w", err)
		}
		for _, r := range due {
			latest[pushKey{r.SubscriptionID, notifyprefs.Event(r.Event)}] = r.DueAt
		}
	}
	var rows pushRows
	for _, k := range order {
		news := groups[k]
		var err error
		switch last, recent := latest[k]; {
		case !foldable(k.event):
			for _, d := range news {
				if err = rows.add(newID(), k.browser, d, false, 1, time.Time{}); err != nil {
					return err
				}
			}
		case grown[k]:
		case recent:
			err = rows.add(newID(), k.browser, news[0], true, len(news), last.Add(BurstWindow))
		default:
			err = rows.add(newID(), k.browser, news[0], len(news) > 1, len(news), time.Time{})
		}
		if err != nil {
			return err
		}
	}
	if len(rows.ids) == 0 {
		return nil
	}
	if err := q.InsertPersonalPushes(ctx, gen.InsertPersonalPushesParams{
		OrgID: orgID, Ids: rows.ids, UserIds: rows.users, SubscriptionIds: rows.browsers, Events: rows.events,
		Summaries: rows.summaries, Counts: rows.counts, Subjects: rows.subjects, Links: rows.links, HostIds: rows.hosts,
		NotBefores: rows.notBefore,
	}); err != nil {
		return fmt.Errorf("queue pushes: %w", err)
	}
	return nil
}
