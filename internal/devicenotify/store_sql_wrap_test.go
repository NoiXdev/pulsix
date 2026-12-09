package devicenotify_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/devicenotify"
)

// TestSQLStoreWrapsDatabaseFailures fails the statement behind each read
// and write of the notice store in turn (testdb.QueryFailer): the failure
// comes back wrapped with what the store did, the driver's error still
// reachable.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	st := devicenotify.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	org := uuid.New()
	inTx := func(fn func(tx pgx.Tx) error) error { return st.InOrgTx(ctx, org, fn) }
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"Candidates", "DeviceNotifyCandidates", "list device notification candidates: ", func() error { _, err := st.Candidates(ctx, 5); return err }},
		{"Counts", "CountDeviceNotifyWaiting", "count waiting devices: ", func() error {
			return inTx(func(tx pgx.Tx) error { _, _, err := st.Counts(ctx, tx, org); return err })
		}},
		{"MarkAnnounced", "MarkDevicesAnnounced", "mark devices announced: ", func() error {
			return inTx(func(tx pgx.Tx) error { return st.MarkAnnounced(ctx, tx, org) })
		}},
		{"SaveState", "UpdateDeviceNotifyState", "save device notification state: ", func() error {
			return inTx(func(tx pgx.Tx) error { return st.SaveState(ctx, tx, org, devicenotify.State{}) })
		}},
		{"OrgNames", "DeviceNotifyOrgNames", "read organization names: ", func() error {
			return inTx(func(tx pgx.Tx) error { _, _, err := st.OrgNames(ctx, tx, org); return err })
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failer.Fail(tt.query, 1)
			defer failer.Reset()
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
