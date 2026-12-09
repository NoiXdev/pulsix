// A rollout link's expiry and a pairing code's are written from the
// manager's clock, so whatever checks them uses that clock too, never the
// database's now() (backlog 2.165). These tests skew the manager's clock
// against the real database's.
package rollout_test

import (
	"errors"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/rollout"
)

func TestPairingFollowsTheManagerClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		skew time.Duration
	}{
		{"manager behind", -15 * time.Minute},
		{"manager ahead", 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, "pairclock")
			minted := time.Now().Add(tc.skew)
			w.setClockTo(minted)
			l := w.link(t, func(in *rollout.LinkInput) { in.ExpiresAt = minted.Add(24 * time.Hour) })
			live, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID))
			if err != nil {
				t.Fatal(err)
			}
			stale, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID))
			if err != nil {
				t.Fatal(err)
			}

			// A minute later on the manager's clock both codes are live,
			// whatever the database's clock says.
			w.setClockTo(minted.Add(time.Minute))
			if _, err := w.svc.Preview(bg, live.Code); err != nil {
				t.Fatalf("preview a minute after minting = %v", err)
			}
			if _, _, _, err := w.svc.Exchange(bg, live.Code); err != nil {
				t.Fatalf("exchange a minute after minting = %v", err)
			}

			// Past the code's lifetime on the manager's clock it is gone,
			// although the database's clock may not have reached it.
			w.setClockTo(minted.Add(rollout.PairingTTL))
			if _, err := w.svc.Preview(bg, stale.Code); !errors.Is(err, rollout.ErrRefused) {
				t.Fatalf("preview a lifetime after minting = %v, want ErrRefused", err)
			}
			if _, _, _, err := w.svc.Exchange(bg, stale.Code); !errors.Is(err, rollout.ErrRefused) {
				t.Fatalf("exchange a lifetime after minting = %v, want ErrRefused", err)
			}
		})
	}
}

func TestLinkExpiryFollowsTheManagerClock(t *testing.T) {
	for _, tc := range []struct {
		name string
		skew time.Duration
	}{
		{"manager behind", -2 * time.Hour},
		{"manager ahead", 2 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, "linkclock")
			created := time.Now().Add(tc.skew)
			w.setClockTo(created)
			l := w.link(t, func(in *rollout.LinkInput) { in.ExpiresAt = created.Add(time.Hour) })

			// Live on the manager's clock: the page, a code and a device.
			w.setClockTo(created.Add(time.Hour - time.Minute))
			if _, err := w.svc.Page(bg, w.svc.LinkToken(l.ID)); err != nil {
				t.Fatalf("page of a live link = %v", err)
			}
			if _, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID)); err != nil {
				t.Fatalf("pairing on a live link = %v", err)
			}
			if _, err := w.enrol(l.ID, "laptop"); err != nil {
				t.Fatalf("device on a live link = %v", err)
			}

			// Expired on the manager's clock: refused everywhere.
			w.setClockTo(created.Add(time.Hour))
			if _, err := w.svc.Page(bg, w.svc.LinkToken(l.ID)); !errors.Is(err, rollout.ErrRefused) {
				t.Fatalf("page of an expired link = %v, want ErrRefused", err)
			}
			if _, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID)); !errors.Is(err, rollout.ErrRefused) {
				t.Fatalf("pairing on an expired link = %v, want ErrRefused", err)
			}
			if _, err := w.enrol(l.ID, "phone"); !errors.Is(err, rollout.ErrRefused) {
				t.Fatalf("device on an expired link = %v, want ErrRefused", err)
			}
		})
	}
}
