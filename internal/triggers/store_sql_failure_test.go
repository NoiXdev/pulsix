package triggers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/triggers"
)

// TestStoreSurfacesDatabaseFailures: every call hands a database failure
// back, named, instead of an empty answer, a not-found or a half write.
func TestStoreSurfacesDatabaseFailures(t *testing.T) {
	s := triggers.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	now := time.Now()
	tr := triggers.Trigger{ID: id, OrgID: org, Name: "t"}
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"Create", "create trigger: ", func() error { _, err := s.Create(dead, tr, []byte("sealed")); return err }},
		{"Get", "get trigger: ", func() error { _, err := s.Get(dead, org, id); return err }},
		{"Resolve", "resolve trigger: ", func() error { _, _, err := s.Resolve(dead, id); return err }},
		{"List", "list triggers: ", func() error { _, err := s.List(dead, org, triggers.ListFilter{}); return err }},
		{"Update", "update trigger: ", func() error { _, err := s.Update(dead, tr, 1); return err }},
		{"SetSecret", "set trigger secret: ", func() error { _, err := s.SetSecret(dead, org, id, []byte("s")); return err }},
		{"SetSecretAt", "set trigger secret: ", func() error { _, err := s.SetSecretAt(dead, org, id, 1, []byte("s")); return err }},
		{"Disable", "disable trigger: ", func() error { _, err := s.Disable(dead, org, id); return err }},
		{"DisableForReview", "disable trigger for review: ", func() error { _, _, err := s.DisableForReview(dead, org, id); return err }},
		{"EnableAt", "enable trigger: ", func() error { _, err := s.EnableAt(dead, org, id, 1); return err }},
		{"LockForReview", "lock trigger: ", func() error { _, err := s.LockForReview(dead, org, id); return err }},
		{"ClearReasonAt", "clear trigger disabled reason: ", func() error { _, err := s.ClearReasonAt(dead, org, id, 1); return err }},
		{"ListForReview", "list triggers for review: ", func() error { _, err := s.ListForReview(dead, org, []uuid.UUID{id}, nil); return err }},
		{"Delete", "delete trigger: ", func() error { return s.Delete(dead, org, id) }},
		{"Deliveries", "list deliveries: ", func() error { _, err := s.Deliveries(dead, org, id, 10); return err }},
		{"TakeToken", "take trigger token: ", func() error {
			_, _, err := s.TakeToken(dead, org, id, triggers.RateLimit{}, now)
			return err
		}},
		{"RecordDelivery", "record delivery: ", func() error { return s.RecordDelivery(dead, triggers.Delivery{OrgID: org, TriggerID: id}) }},
		{"NoteRateLimited", "note rate-limited delivery: ", func() error { return s.NoteRateLimited(dead, org, id, "", now) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}
