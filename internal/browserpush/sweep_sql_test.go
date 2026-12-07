package browserpush

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestBrowsersSurviveADatabaseFailureAtEveryStep fails each statement of a
// browser's life in turn (testdb.QueryFailer.Sweep): the installation's
// key pair is ensured, a person's browser registers, is confirmed for its
// session, shows in the status and is removed. Each run is a fresh
// organization and person. Every failed statement fails its call with the
// cause.
func TestBrowsersSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	box := masterBox(3)
	steps := failer.Sweep(t, func() func() error {
		f := fixtureOn(t, d)
		user, session := f.person(t)
		p256dh, auth := browserKeys(t)
		svc := f.service()
		endpoint := "https://fcm.googleapis.com/fcm/send/" + user.String()
		return func() error {
			if _, err := EnsureKeys(context.Background(), f.store, box, rand.Reader, nil); err != nil {
				return err
			}
			if err := svc.Register(context.Background(), user, session, endpoint, p256dh, auth, "Firefox"); err != nil {
				return err
			}
			if _, err := svc.Confirm(context.Background(), user, session, endpoint, p256dh, auth); err != nil {
				return err
			}
			st, err := svc.Status(context.Background(), user)
			if err != nil {
				return err
			}
			for _, b := range st.Browsers {
				if err := svc.Remove(context.Background(), user, b.ID); err != nil {
					return err
				}
			}
			return nil
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 8 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
