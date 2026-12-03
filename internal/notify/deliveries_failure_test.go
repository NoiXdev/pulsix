package notify_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notify"
)

// brokenLog is fakeLog with its writes scripted to fail.
type brokenLog struct {
	fakeLog
	insertErr, trimErr error
}

func (b *brokenLog) InsertDelivery(ctx context.Context, d notify.Delivery) error {
	if b.insertErr != nil {
		return b.insertErr
	}
	return b.fakeLog.InsertDelivery(ctx, d)
}

func (b *brokenLog) TrimDeliveries(ctx context.Context, org, ch uuid.UUID, keep int) error {
	if b.trimErr != nil {
		return b.trimErr
	}
	return b.fakeLog.TrimDeliveries(ctx, org, ch, keep)
}

// TestDeliveryMethodsNameAMissingDependency: a service wired without the
// delivery log or the sender fails with a message naming the missing
// field instead of a nil-pointer panic.
func TestDeliveryMethodsNameAMissingDependency(t *testing.T) {
	w := newWorld(t)
	id := uuid.Must(uuid.NewV7())
	tests := []struct {
		name string
		call func() error
		want string
	}{
		{"SendTest without both", func() error {
			_, err := w.svc.SendTest(ctx, notify.OrgRef{ID: w.org}, id)
			return err
		}, "Deps.Sender and Deps.Deliveries"},
		{"Deliveries", func() error { _, err := w.svc.Deliveries(ctx, w.org, id, 10); return err }, "Deliveries needs Deps.Deliveries"},
		{"Delivery", func() error { _, err := w.svc.Delivery(ctx, w.org, id, id); return err }, "Delivery needs Deps.Deliveries"},
		{"ResendDelivery", func() error { _, err := w.svc.ResendDelivery(ctx, w.org, id, id); return err }, "ResendDelivery needs Deps.Deliveries"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to name %q", err, tt.want)
			}
		})
	}

	onlySender := notify.NewService(notify.Deps{Channels: w.channels, Box: fakeBox{}, Mail: w.mail, Sender: &countingSender{}})
	if _, err := onlySender.SendTest(ctx, notify.OrgRef{ID: w.org}, id); err == nil || !strings.Contains(err.Error(), "needs Deps.Deliveries,") {
		t.Fatalf("SendTest without a log = %v, want it to name Deps.Deliveries only", err)
	}
}

func TestDeliveryReadsOfAnUnknownChannelAreNotFound(t *testing.T) {
	w := newWorld(t)
	svc := notify.NewService(notify.Deps{Channels: w.channels, Deliveries: &fakeLog{}, Box: fakeBox{}, Mail: w.mail, Sender: &countingSender{}})
	unknown := uuid.Must(uuid.NewV7())
	if _, err := svc.Delivery(ctx, w.org, unknown, unknown); !errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("Delivery() error = %v, want ErrNotFound", err)
	}
	if _, err := svc.ResendDelivery(ctx, w.org, unknown, unknown); !errors.Is(err, notify.ErrNotFound) {
		t.Fatalf("ResendDelivery() error = %v, want ErrNotFound", err)
	}
}

func TestSendTestLogWriteFailures(t *testing.T) {
	w := newWorld(t)
	var logged bytes.Buffer
	log := &brokenLog{}
	sender := &countingSender{}
	svc := notify.NewService(notify.Deps{
		Channels: w.channels, Deliveries: log, Box: fakeBox{}, Mail: w.mail, Sender: sender,
		Log: slog.New(slog.NewTextHandler(&logged, nil)),
	})
	ch, err := svc.CreateChannel(ctx, w.org, w.actor, webhookInput("ops hook"))
	if err != nil {
		t.Fatal(err)
	}
	org := notify.OrgRef{ID: w.org, Slug: "acme", Name: "Acme"}

	// The send happened, but recording it failed: the operator is told,
	// because the log would otherwise not show the attempt.
	log.insertErr = errors.New("disk full")
	if _, err := svc.SendTest(ctx, org, ch.ID); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("SendTest() error = %v, want the insert failure", err)
	}

	// The row is recorded but the trim fails: not the operator's problem,
	// the test send still succeeded and the trim failure is logged.
	log.insertErr, log.trimErr = nil, errors.New("trim timed out")
	d, err := svc.SendTest(ctx, org, ch.ID)
	if err != nil || d.Status != notify.DeliverySent {
		t.Fatalf("SendTest() = %+v, %v; want a sent delivery despite the trim failure", d, err)
	}
	if len(log.rows) != 1 {
		t.Fatalf("recorded rows = %d, want 1", len(log.rows))
	}
	if !strings.Contains(logged.String(), "trim the channel's delivery log") || !strings.Contains(logged.String(), "trim timed out") {
		t.Fatalf("log = %q, want the trim failure", logged.String())
	}
}
