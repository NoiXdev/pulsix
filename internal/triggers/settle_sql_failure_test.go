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

// TestSettleProcessDueStopsAtItsDeadline: a pass whose deadline has
// already passed claims nothing and fires nothing; the due runs stay for
// the next tick.
func TestSettleProcessDueStopsAtItsDeadline(t *testing.T) {
	st := triggers.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	fired := 0
	n, err := st.ProcessDue(dead, time.Now(), 10, func(context.Context, triggers.DueRun) triggers.Firing {
		fired++
		return triggers.Firing{}
	})
	if n != 0 || err != nil || fired != 0 {
		t.Fatalf("ProcessDue() = %d, %v after %d fires; want 0, nil and none", n, err, fired)
	}
}

// TestSettleStoreSurfacesDatabaseFailures: the pending-run store hands a
// database failure back instead of "nothing pending" or "none due".
func TestSettleStoreSurfacesDatabaseFailures(t *testing.T) {
	st := triggers.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	now := time.Now()
	fire := func(context.Context, triggers.DueRun) triggers.Firing { return triggers.Firing{} }
	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"Collect", "begin org-scoped transaction: ", func() error {
			_, err := st.Collect(dead, triggers.Collect{ID: id, OrgID: org, TriggerID: id, At: now, Due: now, Deadline: now}, triggers.Delivery{ID: id, OrgID: org, TriggerID: id, At: now})
			return err
		}},
		{"Pending", "get pending run: ", func() error { _, err := st.Pending(dead, org, id); return err }},
		{"FirePending", "begin org-scoped transaction: ", func() error { _, err := st.FirePending(dead, org, id, fire); return err }},
		{"DiscardPending", "begin org-scoped transaction: ", func() error { return st.DiscardPending(dead, org, id, "note") }},
		{"Supersede", "supersede pending run: ", func() error { _, err := st.Supersede(dead, org, id); return err }},
		{"NoteWindow", "settle collected deliveries: ", func() error { return st.NoteWindow(dead, org, id, id, "note") }},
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
