package mcp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/rollout"
)

// TestAssistantCannotMonitorAWaitingDevice: an assistant's update_host
// cannot turn on the monitoring or management of a device that waits for
// approval; that would approve it in effect (fix round 1, finding 4).
func TestAssistantCannotMonitorAWaitingDevice(t *testing.T) {
	f := newOrgFixture(t)
	l, err := f.s.Rollout.CreateLink(f.scoped, f.org, rollout.LinkInput{Name: "staff", DisplayName: "X", ZoneID: f.zone,
		MaxDevices: 2, ExpiresAt: time.Now().Add(time.Hour), NeedsApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	var dev rollout.Device
	if err := f.s.DB.WithWriteTx(f.scoped, f.org, func(ctx context.Context) error {
		dev, err = f.s.Rollout.EnrolDevice(ctx, f.org, l.ID, "mac")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cs := mustConnect(t, f.s, f.token)
	for _, fields := range []map[string]any{{"monitored": true}, {"managed": true}} {
		text, isErr := call(t, cs, "update_host", map[string]any{"host_id": dev.HostID.String(), "fields": fields})
		if !isErr || !strings.Contains(text, "waits for approval") {
			t.Fatalf("update_host %v = %v %s", fields, isErr, text)
		}
	}
}
