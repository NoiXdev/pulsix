package requestnotify_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/requestnotify"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// skewedClock is a manager clock set apart from the database's.
type skewedClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *skewedClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *skewedClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

// requestAt stores a pending run request created at created.
func (w *sqlWorld) requestAt(t *testing.T, created time.Time, expiresIn time.Duration) uuid.UUID {
	t.Helper()
	r := runrequests.Request{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Kind: runrequests.KindRun, TemplateID: w.template, TemplateRevision: 1,
		Reason: "please", RequestedByUser: w.user, Status: runrequests.StatusPending, CreatedAt: created, ExpiresAt: created.Add(expiresIn),
	}
	if err := w.requests.Insert(w.ctx, r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// closedNotices are the follow-ups queued for id.
func (w *sqlWorld) closedNotices(t *testing.T, id uuid.UUID) []delivery {
	t.Helper()
	var out []delivery
	for _, d := range w.deliveries(t) {
		if d.key == "run-request:"+id.String()+":closed" {
			out = append(out, d)
		}
	}
	return out
}

// TestNoticeClaimsFollowTheManagerClock: a run request's expiry and its
// decision time are written from the manager's clock, so the notifier's
// scans judge them on that clock too, never the database's now() (backlog
// 2.165). With the manager ten minutes behind or ahead of the database, a
// request is announced while it is live on the manager's clock, followed up
// as expired once it lapses there, and an approved run is followed up only
// once it stood ApprovalSettle on the manager's clock.
func TestNoticeClaimsFollowTheManagerClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		skew time.Duration
	}{
		{"manager behind", -10 * time.Minute},
		{"manager ahead", 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now().Add(tc.skew)
			clock := &skewedClock{at: start}
			w := newSQLWorld(t, "rrn-clock", clock.now)
			if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
				t.Fatal(err)
			}
			expiring := w.requestAt(t, start, 5*time.Minute)
			approved := w.requestAt(t, start, time.Hour)

			w.tick(t)
			if got := w.deliveries(t); len(got) != 2 {
				t.Fatalf("deliveries %+v, want both requests announced while live on the manager's clock", got)
			}
			if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
				t.Fatal(err)
			}
			if ok, err := w.requests.Decide(w.ctx, w.org, approved, runrequests.StatusApproved, w.user, start, "", jobs.ApprovedRun{}, nil); err != nil || !ok {
				t.Fatalf("approve: %v %v", ok, err)
			}

			// Just before the expiry and the settle on the manager's clock:
			// nothing ended yet.
			clock.set(start.Add(requestnotify.ApprovalSettle - time.Second))
			w.tick(t)
			for _, id := range []uuid.UUID{expiring, approved} {
				if got := w.closedNotices(t, id); len(got) != 0 {
					t.Fatalf("follow-ups %+v before the end on the manager's clock", got)
				}
			}

			// At the expiry and the settle on the manager's clock: both
			// followed up, the pending one as expired.
			clock.set(start.Add(requestnotify.ApprovalSettle))
			w.tick(t)
			if got := w.closedNotices(t, expiring); len(got) != 1 || got[0].ev.Request.Status != "expired" {
				t.Fatalf("follow-ups of the expiring request %+v, want one saying expired", got)
			}
			if got := w.closedNotices(t, approved); len(got) != 1 || got[0].ev.Request.Status != "approved" {
				t.Fatalf("follow-ups of the approved run %+v, want one saying approved", got)
			}
		})
	}
}

// TestClaimCloseJudgesExpiryAtNow: the direct follow-up's status is a
// pending request's expiry judged at the manager's time it is given.
func TestClaimCloseJudgesExpiryAtNow(t *testing.T) {
	w := newSQLWorld(t, "rrn-claim-close")
	store := requestnotify.NewSQLStore(w.d)
	start := time.Now().Add(time.Hour) // a manager an hour ahead
	live := w.requestAt(t, start, time.Minute)
	lapsed := w.requestAt(t, start, time.Minute)
	for id, want := range map[uuid.UUID]runrequests.Status{live: runrequests.StatusPending, lapsed: runrequests.StatusExpired} {
		at := start
		if want == runrequests.StatusExpired {
			at = start.Add(time.Minute)
		}
		claimed, _, status, err := store.ClaimClose(bg, w.org, id, at)
		if err != nil || !claimed || status != want {
			t.Fatalf("ClaimClose = %v, %v, %v; want claimed, %v", claimed, status, err, want)
		}
	}
}
