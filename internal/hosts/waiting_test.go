package hosts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
)

// waitingSet is the rollout links' waiting list, as the hosts service
// asks it.
type waitingSet map[uuid.UUID]bool

func (w waitingSet) IsWaiting(_ context.Context, _, hostID uuid.UUID) (bool, error) {
	return w[hostID], nil
}

// TestWaitingDeviceRefusesCapabilityEdits: while a device a rollout link
// enrolled waits for approval, nothing but the approval turns its
// monitoring or management on or changes its kind, whoever asks (fix
// round 1, finding 4).
func TestWaitingDeviceRefusesCapabilityEdits(t *testing.T) {
	st := newFakeHostStore()
	waiting := waitingSet{}
	svc := hosts.NewService(st, time.Now)
	svc.SetWaitingDevices(waiting)
	org := uuid.Must(uuid.NewV7())
	zone, err := svc.CreateZone(ctx, org, "fra", "Falkenstein")
	if err != nil {
		t.Fatal(err)
	}
	h, err := svc.CreateHost(ctx, org, hosts.HostInput{Name: "johns-mac", ZoneID: zone.ID, Kind: hosts.KindClient})
	if err != nil {
		t.Fatal(err)
	}
	waiting[h.ID] = true
	on, off := true, false
	for name, try := range map[string]func() error{
		"monitored on": func() error { _, err := svc.SetCapabilities(ctx, org, h.ID, nil, &on); return err },
		"managed on":   func() error { _, err := svc.SetCapabilities(ctx, org, h.ID, &on, nil); return err },
		"update monitored": func() error {
			_, err := svc.UpdateHost(ctx, org, h.ID, h.Revision, hosts.HostInput{Name: h.Name, ZoneID: zone.ID, Monitored: true})
			return err
		},
		"update managed": func() error {
			_, err := svc.UpdateHost(ctx, org, h.ID, h.Revision, hosts.HostInput{Name: h.Name, ZoneID: zone.ID, Managed: true})
			return err
		},
		"update kind": func() error {
			_, err := svc.UpdateHost(ctx, org, h.ID, h.Revision, hosts.HostInput{Name: h.Name, ZoneID: zone.ID, Kind: hosts.KindServer})
			return err
		},
	} {
		if err := try(); !errors.Is(err, hosts.ErrAwaitingApproval) {
			t.Errorf("%s = %v, want ErrAwaitingApproval", name, err)
		}
	}
	// Turning things off and renaming stay allowed.
	if _, err := svc.SetCapabilities(ctx, org, h.ID, &off, &off); err != nil {
		t.Fatalf("off = %v", err)
	}
	cur, _ := svc.GetHost(ctx, org, h.ID)
	if _, err := svc.UpdateHost(ctx, org, h.ID, cur.Revision, hosts.HostInput{Name: "johns-mac-2", ZoneID: zone.ID, Kind: hosts.KindClient}); err != nil {
		t.Fatalf("rename = %v", err)
	}
	// Once approved, nothing is refused.
	waiting[h.ID] = false
	if _, err := svc.SetCapabilities(ctx, org, h.ID, nil, &on); err != nil {
		t.Fatalf("after approval = %v", err)
	}
}
