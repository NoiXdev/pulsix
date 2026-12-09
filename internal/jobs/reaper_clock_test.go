package jobs_test

import (
	"crypto/rand"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestReaperStalenessFollowsTheManagerClock: the claim stamps claimed_at
// and started_at from the manager's clock (2.164 fix round 1, the 2.163
// pattern), the clock the reaper's staleness cutoff comes from. With the
// manager's clock ten minutes ahead of the database's, a claim stamped by
// the database would look ten minutes old at once and be requeued at the
// next sweep; ten minutes behind, a dead worker's claim would only be
// reaped after eleven. Either way the claim is stale exactly 60 s after it
// was made, on the manager's clock.
func TestReaperStalenessFollowsTheManagerClock(t *testing.T) {
	d := testdb.Open(t)
	for name, skew := range map[string]time.Duration{"ahead": 10 * time.Minute, "behind": -10 * time.Minute} {
		t.Run("the manager clock "+name, func(t *testing.T) {
			org := seedOrg(t, gen.New(d.Pool()), "jobs-reaper-clock-"+name)
			zone := seedZone(t, d, org)
			clock := &offsetClock{}
			clock.advance(skew)
			queue := jobs.NewSQLQueue(d, fakeSealer{}, emptySources{}, emptySources{}, emptySources{}, emptySources{}, clock.Now, rand.Reader)
			queue.SetKeyPins(emptyPins{})
			reaper := jobs.NewReaper(queue, 0, 0)

			before := clock.Now()
			claim := claimOne(t, d, org, zone, queue)
			after := clock.Now()
			id := uuid.MustParse(claim.Job.GetId())
			var claimedAt, startedAt time.Time
			if err := d.Pool().QueryRow(ctx, `SELECT claimed_at, started_at FROM jobs WHERE id = $1`, id).Scan(&claimedAt, &startedAt); err != nil {
				t.Fatal(err)
			}

			// A fresh claim is not stale.
			if requeued, failed, err := reaper.Sweep(ctx); err != nil || requeued != 0 || failed != 0 {
				t.Fatalf("Sweep right after the claim = %d/%d, %v; want nothing", requeued, failed, err)
			}
			// 61 s later on the manager's clock it is.
			clock.advance(61 * time.Second)
			if requeued, failed, err := reaper.Sweep(ctx); err != nil || requeued != 1 || failed != 0 {
				t.Fatalf("Sweep 61 s after the claim = %d/%d, %v; want the claim requeued", requeued, failed, err)
			}
			for what, at := range map[string]time.Time{"claimed_at": claimedAt, "started_at": startedAt} {
				if at.Before(before.Add(-time.Millisecond)) || at.After(after.Add(time.Millisecond)) {
					t.Fatalf("%s = %v, want the manager's time between %v and %v", what, at, before, after)
				}
			}
		})
	}
}
