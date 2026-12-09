package notify_test

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notify"
)

// TestOutboxDueTimeFollowsTheManagerClock: the outbox decides when a
// delivery is due on the manager's clock (at once, or at a delivery
// window's opening), while the dispatcher's claim compares the due time
// with the database's clock, which also measures the leases and retries
// (backlog 2.80). The due time is therefore stored as the database's now
// plus the manager's delay (backlog 2.165 fix round 1): a manager ten
// minutes ahead of the database no longer queues every message ten
// minutes late, and one behind no longer sends a held message early.
func TestOutboxDueTimeFollowsTheManagerClock(t *testing.T) {
	for _, tc := range []struct {
		name    string
		skew    time.Duration
		delay   time.Duration // after the manager's now
		claimed bool
	}{
		{"manager ahead, due at once", 10 * time.Minute, 0, true},
		{"manager behind, held five minutes", -10 * time.Minute, 5 * time.Minute, false},
		{"manager behind, due at once", -10 * time.Minute, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testdb.Open(t)
			ch := seedChannel(t, d, seedOrg(t, d, "outbox-clock"))
			managerNow := time.Now().Add(tc.skew)
			outbox := notify.NewOutbox(d, "https://pulsix.example.test", func() time.Time { return managerNow }, rand.Reader, nil)
			err := d.WithOrg(ctx, ch.OrgID, func(tx pgx.Tx) error {
				return outbox.EnqueueAt(db.WithOrgScope(ctx, ch.OrgID), tx, ch.OrgID, "test:"+uuid.NewString(),
					notify.Event{Kind: notify.EventTest}, []uuid.UUID{ch.ID}, managerNow.Add(tc.delay))
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := notify.NewDeliverySQLStore(d).Claim(ctx, time.Minute, 10)
			if err != nil {
				t.Fatal(err)
			}
			if claimed := len(got) == 1; claimed != tc.claimed {
				t.Fatalf("claimed %d deliveries, want claimed %v", len(got), tc.claimed)
			}
		})
	}
}
