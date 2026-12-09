package backup_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/backup"
)

// TestSQLStoreWrapsDatabaseFailures: every store method hands a database
// failure (a cancelled context) back wrapped with what it did, the
// driver's error still reachable.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	store, _, _ := sqlStore(t)
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	id, now := uuid.New(), time.Now()
	tests := []struct {
		name, want string
		call       func() error
	}{
		{"LoadSetting", "get instance setting: ", func() error { _, _, err := store.LoadSetting(dead, "k"); return err }},
		{"SaveSetting", "save instance setting: ", func() error { return store.SaveSetting(dead, "k", []byte("v")) }},
		{"AnyRunning", "check running backups: ", func() error { _, err := store.AnyRunning(dead); return err }},
		{"AbandonRunning", "abandon running backups: ", func() error { _, err := store.AbandonRunning(dead, now, "r"); return err }},
		{"SlotClaimed", "check backup slot: ", func() error { _, err := store.SlotClaimed(dead, now); return err }},
		{"InsertAttempt", "insert backup attempt: ", func() error {
			_, _, err := store.InsertAttempt(dead, backup.NewAttempt{Kind: backup.KindManual, StartedAt: now})
			return err
		}},
		{"FinishAttempt", "finish backup attempt: ", func() error { return store.FinishAttempt(dead, id, backup.Finish{State: backup.StateFailed, At: now}) }},
		{"RecentAttempts", "list recent backup attempts: ", func() error { _, err := store.RecentAttempts(dead, 5); return err }},
		{"InterruptedSlots", "list interrupted backup slots: ", func() error { _, err := store.InterruptedSlots(dead, now); return err }},
		{"MarkNotified", "mark backup notified: ", func() error { _, err := store.MarkNotified(dead, id, now); return err }},
		{"InstanceAdminEmails", "list instance administrator emails: ", func() error { _, err := store.InstanceAdminEmails(dead); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
