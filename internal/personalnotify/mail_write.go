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

// mailRows is a bulk insert's columns.
type mailRows struct {
	ids, users, hosts       []uuid.UUID
	events, subjects, links []string
	summaries               []bool
	counts                  []int32
	notBefore               []time.Time
}

func (r *mailRows) add(id uuid.UUID, d delivery, summary bool, count int, notBefore time.Time) error {
	raw, err := json.Marshal(d.subject)
	if err != nil {
		return fmt.Errorf("encode a mail: %w", err)
	}
	r.ids, r.users, r.hosts = append(r.ids, id), append(r.users, d.user), append(r.hosts, d.host)
	r.events, r.subjects, r.links = append(r.events, string(d.event)), append(r.subjects, string(raw)), append(r.links, d.link)
	r.summaries, r.counts = append(r.summaries, summary), append(r.counts, int32(count)) //nolint:gosec // bounded by the pass's batch
	r.notBefore = append(r.notBefore, notBefore)
	return nil
}

// writeMails queues ds as orgID's personal mails (4.44b R5). Per person
// and event (the in-app burst key) the new notices
//   - join the key's pending summary while nobody has claimed it;
//   - otherwise, when a mail of the key was due within BurstWindow, start
//     a pending summary due one window after it, which gathers what
//     follows until it is claimed;
//   - otherwise go at once: one mail, or one summary for several.
//
// Device notices never fold (4.44a F3): each is its own mail. A summary
// row keeps the first notice's subject and link, so one that gathers
// nothing more is sent as that single notice. Like writeItems it costs a
// fixed number of statements, and its times are the database's, as the
// dispatcher's claim compares them.
func writeMails(ctx context.Context, q *gen.Queries, orgID uuid.UUID, ds []delivery, newID func() uuid.UUID) error {
	if len(ds) == 0 {
		return nil
	}
	var order []burstKey
	groups := map[burstKey][]delivery{}
	for _, d := range ds {
		k := burstKey{d.user, d.event}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
	}

	var gUsers []uuid.UUID
	var gEvents []string
	var gAdded []int32
	for _, k := range order {
		if foldable(k.event) {
			gUsers, gEvents = append(gUsers, k.user), append(gEvents, string(k.event))
			gAdded = append(gAdded, int32(len(groups[k]))) //nolint:gosec // bounded by the pass's batch
		}
	}
	grown := map[burstKey]bool{}
	latest := map[burstKey]time.Time{}
	if len(gUsers) > 0 {
		rows, err := q.GrowPendingPersonalMails(ctx, gen.GrowPendingPersonalMailsParams{OrgID: orgID, UserIds: gUsers, Events: gEvents, Added: gAdded})
		if err != nil {
			return fmt.Errorf("grow pending mail summaries: %w", err)
		}
		for _, r := range rows {
			grown[burstKey{r.UserID, notifyprefs.Event(r.Event)}] = true
		}
		due, err := q.LatestPersonalMailDue(ctx, gen.LatestPersonalMailDueParams{
			OrgID: orgID, UserIds: gUsers, BurstWindow: pgtype.Interval{Microseconds: BurstWindow.Microseconds(), Valid: true},
		})
		if err != nil {
			return fmt.Errorf("find recent mails: %w", err)
		}
		for _, r := range due {
			latest[burstKey{r.UserID, notifyprefs.Event(r.Event)}] = r.DueAt
		}
	}

	var rows mailRows
	for _, k := range order {
		news := groups[k]
		var err error
		switch last, recent := latest[k]; {
		case !foldable(k.event):
			for _, d := range news {
				if err = rows.add(newID(), d, false, 1, time.Time{}); err != nil {
					return err
				}
			}
		case grown[k]:
		case recent:
			err = rows.add(newID(), news[0], true, len(news), last.Add(BurstWindow))
		default:
			err = rows.add(newID(), news[0], len(news) > 1, len(news), time.Time{})
		}
		if err != nil {
			return err
		}
	}
	if len(rows.ids) == 0 {
		return nil
	}
	if err := q.InsertPersonalMails(ctx, gen.InsertPersonalMailsParams{
		OrgID: orgID, Ids: rows.ids, UserIds: rows.users, Events: rows.events, Summaries: rows.summaries,
		Counts: rows.counts, Subjects: rows.subjects, Links: rows.links, HostIds: rows.hosts, NotBefores: rows.notBefore,
	}); err != nil {
		return fmt.Errorf("queue mails: %w", err)
	}
	return nil
}
