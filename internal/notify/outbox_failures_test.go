package notify_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/notify"
)

// TestOutboxSurfacesDatabaseFailures: every outbox write and read run in
// the caller's transaction hands a failure there back behind its own wrap
// text instead of queueing half a delivery.
func TestOutboxSurfacesDatabaseFailures(t *testing.T) {
	w := newOutboxWorld(t, "outbox-failures")
	dead, cancel := context.WithCancel(ctx)
	cancel()
	ev := notify.Event{Kind: notify.EventAlertBatch, At: time.Now(), Org: notify.OrgRef{ID: w.org, Name: "Acme"}}
	chans := []uuid.UUID{w.chA.ID}
	digest := notify.DueDigest{OrgID: w.org, Occurrence: time.Now(), Timezone: "UTC"}
	for _, c := range []struct {
		name, want string
		call       func(context.Context, *testing.T) error
	}{
		{"Enqueue", "begin notification savepoint: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			return w.outbox.Enqueue(c, tx, w.org, "k", ev, chans)
		}},
		{"EnqueueAt", "begin notification savepoint: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			return w.outbox.EnqueueAt(c, tx, w.org, "k", ev, chans, time.Now())
		}},
		{"EnqueueDigest", "begin notification savepoint: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			return w.outbox.EnqueueDigest(c, tx, digest, notify.DigestSummary{})
		}},
		{"EnqueueDecision", "begin notification savepoint: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			return w.outbox.EnqueueDecision(c, tx, notify.Decision{OrgID: w.org, ScheduleID: w.schedule, RunID: uuid.New(), Outcome: "skipped_maintenance", DecidedAt: time.Now()})
		}},
		{"FollowUpDecision", "begin notification savepoint: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			return w.outbox.FollowUpDecision(c, tx, notify.FollowUpDecision{OrgID: w.org, ScheduleID: w.schedule, RowID: uuid.New(), Category: notify.CategorySkipped, DecidedAt: time.Now()})
		}},
		{"Withdraw", "withdraw notification deliveries: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			_, err := w.outbox.Withdraw(c, tx, w.org, "k")
			return err
		}},
		{"ChannelsOf", "list notification delivery channels: ", func(c context.Context, t *testing.T) error {
			tx := beginOutboxTx(t, w)
			_, err := w.outbox.ChannelsOf(c, tx, w.org, "k")
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(dead, t); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	if got := w.queued(t); len(got) != 0 {
		t.Fatalf("queued %+v after the failures", got)
	}
}

// TestEnqueueDigestWithoutDigestChannelsQueuesNothing: an organization
// with no channel taking the digest gets none queued.
func TestEnqueueDigestWithoutDigestChannelsQueuesNothing(t *testing.T) {
	w := newOutboxWorld(t, "outbox-no-digest")
	tx := beginOutboxTx(t, w)
	if err := w.outbox.EnqueueDigest(ctx, tx, notify.DueDigest{OrgID: w.org, Occurrence: time.Now(), Timezone: "UTC"}, notify.DigestSummary{}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.queued(t); len(got) != 0 {
		t.Fatalf("queued %+v without a digest channel", got)
	}
}

// beginOutboxTx opens a transaction on the world's database, rolled back
// when the test ends.
func beginOutboxTx(t *testing.T, w *outboxWorld) pgx.Tx {
	t.Helper()
	tx, err := w.d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}
