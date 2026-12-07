package rollout_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rollout"
)

// TestRolloutSurvivesADatabaseFailureAtEveryStep fails each statement of a
// rollout link's life in turn (testdb.QueryFailer.Sweep): a link is
// created and listed, its page shown, a device pairs through it (start,
// preview, exchange) and enrols, waits, is approved, a second one is
// rejected, and the link is revoked. Each run is a fresh organization.
// Every failed statement fails its call with the cause.
func TestRolloutSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		w := newWorldOn(t, d, "rollout-sweep-"+strconv.Itoa(n))
		return func() error {
			l, err := w.svc.CreateLink(w.ctx, w.org, rollout.LinkInput{Name: "staff", DisplayName: "Example GmbH", ZoneID: w.zone, MaxDevices: 5,
				ExpiresAt: time.Now().Add(24 * time.Hour), NeedsApproval: true, CreatedBy: &w.user, AllowProbing: true})
			if err != nil {
				return err
			}
			if _, err := w.svc.ListLinks(w.ctx, w.org); err != nil {
				return err
			}
			if _, err := w.svc.GetLink(w.ctx, w.org, l.ID); err != nil {
				return err
			}
			tok := w.svc.LinkToken(l.ID)
			if _, err := w.svc.Page(context.Background(), tok); err != nil {
				return err
			}
			c, err := w.svc.StartPairing(context.Background(), tok)
			if err != nil {
				return err
			}
			if _, err := w.svc.Preview(context.Background(), c.Code); err != nil {
				return err
			}
			if _, _, _, err := w.svc.Exchange(context.Background(), c.Code); err != nil {
				return err
			}
			first, err := w.enrol(l.ID, "laptop-1")
			if err != nil {
				return err
			}
			second, err := w.enrol(l.ID, "laptop-2")
			if err != nil {
				return err
			}
			if _, err := w.svc.ListWaiting(w.ctx, w.org); err != nil {
				return err
			}
			if _, err := w.svc.Approve(w.ctx, w.org, first.HostID, &w.user); err != nil {
				return err
			}
			if _, err := w.svc.Reject(w.ctx, w.org, second.HostID); err != nil {
				return err
			}
			_, _, err = w.svc.RevokeLink(w.ctx, w.org, l.ID, &w.user)
			return err
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 25 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
