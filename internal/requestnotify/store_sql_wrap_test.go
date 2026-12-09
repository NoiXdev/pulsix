package requestnotify_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/requestnotify"
)

// TestSQLStoreWrapsDatabaseFailures fails the statement behind each read
// and claim of the notice store in turn (testdb.QueryFailer): the failure
// comes back wrapped with what the store did, the driver's error still
// reachable.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	st := requestnotify.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	org, id, now := uuid.New(), uuid.New(), time.Now()
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"ClaimToAnnounce", "ClaimRunRequestsToAnnounce", "claim run requests to announce: ", func() error { _, err := st.ClaimToAnnounce(ctx, now, 5); return err }},
		{"ClaimToClose", "ClaimRunRequestsToClose", "claim run requests to close: ", func() error { _, err := st.ClaimToClose(ctx, now, time.Minute, 5); return err }},
		{"ClaimClose", "ClaimRunRequestClose", "claim run request close: ", func() error { _, _, _, err := st.ClaimClose(ctx, org, id, now); return err }},
		{"Names", "RunRequestNoticeNames", "read run request notice names: ", func() error { _, err := st.Names(ctx, org, nil, nil, nil); return err }},
		{"LockStatus", "LockRunRequestForNotice", "lock run request for notice: ", func() error {
			return st.InOrgTx(ctx, org, func(tx pgx.Tx) error { _, _, err := st.LockStatus(ctx, tx, org, id, now); return err })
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
