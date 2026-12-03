package notify_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notify"
)

// TestSQLStoreSurfacesDatabaseFailures: every read and write of the
// channels, their deliveries, the notification rules and the digest hands
// a database failure back, named, instead of an empty answer.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	s := notify.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id, ch := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"GetChannel", "get notification channel: ", func() error { _, err := s.GetChannel(dead, org, id); return err }},
		{"ListChannels", "list notification channels: ", func() error { _, err := s.ListChannels(dead, org); return err }},
		{"UpdateChannel", "update notification channel: ", func() error {
			_, err := s.UpdateChannel(dead, notify.Channel{ID: id, OrgID: org}, 1)
			return err
		}},
		{"DeleteChannel", "delete notification channel: ", func() error { return s.DeleteChannel(dead, org, id) }},
		{"TrimDeliveries", "trim notification deliveries: ", func() error { return s.TrimDeliveries(dead, org, ch, 10) }},
		{"InsertDelivery", "record notification delivery: ", func() error {
			return s.InsertDelivery(dead, notify.Delivery{ID: id, OrgID: org, ChannelID: ch})
		}},
		{"ListDeliveries", "list notification deliveries: ", func() error { _, err := s.ListDeliveries(dead, org, ch, 10); return err }},
		{"GetDelivery", "get notification delivery: ", func() error { _, err := s.GetDelivery(dead, org, ch, id); return err }},
		{"ResendDelivery", "resend notification delivery: ", func() error { _, err := s.ResendDelivery(dead, org, ch, id); return err }},
		{"ScheduleRules", "list schedule notifications: ", func() error { _, err := s.ScheduleRules(dead, org, id); return err }},
		{"TriggerRules", "list trigger notifications: ", func() error { _, err := s.TriggerRules(dead, org, id); return err }},
		{"TemplateRules", "list template notifications: ", func() error { _, err := s.TemplateRules(dead, org, id); return err }},
		{"OrgScheduleCategories", "list org schedule notify events: ", func() error { _, err := s.OrgScheduleCategories(dead, org); return err }},
		{"ReplaceScheduleRules", "begin schedule notifications: ", func() error { return s.ReplaceScheduleRules(dead, org, id, nil) }},
		{"ReplaceTriggerRules", "begin trigger notifications: ", func() error { return s.ReplaceTriggerRules(dead, org, id, nil) }},
		{"ReplaceTemplateRules", "begin template notifications: ", func() error { return s.ReplaceTemplateRules(dead, org, id, nil) }},
		{"GetDigest", "get notification digest: ", func() error { _, _, err := s.GetDigest(dead, org); return err }},
		{"PutDigest", "begin notification digest: ", func() error { return s.PutDigest(dead, org, notify.DigestSettings{}, nil) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}
