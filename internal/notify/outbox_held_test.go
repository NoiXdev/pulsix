package notify_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/notify"
)

// TestOutboxEnqueueAtHoldsAndWithdraws covers the three doors a run
// request's notifications use (backlog 2.117): a delivery queued for a
// later instant waits until then, ChannelsOf names the channels an event
// was queued for, and Withdraw takes the waiting ones back off the queue —
// reporting whether each had been attempted — and leaves a leased one.
func TestOutboxEnqueueAtHoldsAndWithdraws(t *testing.T) {
	w := newOutboxWorld(t, "outbox-held")
	// Six hours after the outbox's clock (newOutboxWorldOn's): the row is
	// due six hours after the database's now (backlog 2.165 fix round 1).
	managerNow := time.Date(2026, 9, 22, 8, 0, 0, 0, time.UTC)
	later := managerNow.Add(6 * time.Hour)
	want := dbNow(t, w.d).Add(6 * time.Hour)
	ev := notify.Event{Kind: notify.EventRunRequestWaiting, At: time.Now(), Org: notify.OrgRef{ID: w.org, Slug: "outbox-held", Name: "Held"}}
	inTx := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := w.d.WithOrg(ctx, w.org, fn); err != nil {
			t.Fatal(err)
		}
	}
	inTx(func(tx pgx.Tx) error {
		return w.outbox.EnqueueAt(ctx, tx, w.org, "rr:waiting", ev, []uuid.UUID{w.chA.ID, w.chB.ID}, later)
	})
	var due time.Time
	if err := w.d.Pool().QueryRow(ctx, `SELECT next_attempt_at FROM notification_deliveries WHERE org_id = $1 AND channel_id = $2`, w.org, w.chA.ID).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if d := due.Sub(want); d < 0 || d > 10*time.Second {
		t.Fatalf("next attempt %v, want about %v", due, want)
	}
	// Nothing is due yet, so the dispatcher's claim takes neither.
	claimed, err := notify.NewDeliverySQLStore(w.d).Claim(context.Background(), time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range claimed {
		if c.Delivery.OrgID == w.org {
			t.Fatalf("a held delivery was claimed: %+v", c.Delivery)
		}
	}

	// B failed once and waits for its retry; A was never tried.
	if _, err := w.d.Pool().Exec(ctx, `UPDATE notification_deliveries SET attempts = 1 WHERE org_id = $1 AND channel_id = $2`, w.org, w.chB.ID); err != nil {
		t.Fatal(err)
	}
	var channels []uuid.UUID
	inTx(func(tx pgx.Tx) (err error) {
		channels, err = w.outbox.ChannelsOf(ctx, tx, w.org, "rr:waiting")
		return err
	})
	if len(channels) != 2 {
		t.Fatalf("channels of = %v", channels)
	}
	var withdrawn map[uuid.UUID]bool
	inTx(func(tx pgx.Tx) (err error) {
		withdrawn, err = w.outbox.Withdraw(ctx, tx, w.org, "rr:waiting")
		return err
	})
	if len(withdrawn) != 2 || withdrawn[w.chA.ID] || !withdrawn[w.chB.ID] {
		t.Fatalf("withdrawn = %v, want A unattempted and B attempted", withdrawn)
	}
	if got := w.queued(t); len(got) != 0 {
		t.Fatalf("left on the queue: %+v", got)
	}

	// A delivery a manager is sending (an unexpired lease) stays.
	inTx(func(tx pgx.Tx) error {
		return w.outbox.EnqueueAt(ctx, tx, w.org, "rr:leased", ev, []uuid.UUID{w.chA.ID}, managerNow)
	})
	if _, err := w.d.Pool().Exec(ctx, `UPDATE notification_deliveries SET locked_until = now() + interval '1 minute', attempts = 1 WHERE org_id = $1 AND event_key = 'rr:leased'`, w.org); err != nil {
		t.Fatal(err)
	}
	inTx(func(tx pgx.Tx) (err error) {
		withdrawn, err = w.outbox.Withdraw(ctx, tx, w.org, "rr:leased")
		return err
	})
	if len(withdrawn) != 0 || len(w.queued(t)) != 1 {
		t.Fatalf("a leased delivery was withdrawn: %v", withdrawn)
	}
}
