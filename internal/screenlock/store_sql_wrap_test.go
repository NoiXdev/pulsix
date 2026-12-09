package screenlock_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/screenlock"
)

// TestSQLStoreWrapsDatabaseFailures fails each statement of the store in
// turn (testdb.QueryFailer): the failure comes back wrapped with what the
// store did, the driver's error still reachable.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := screenlock.NewSQLStore(gen.New(d.Pool()), time.Now)
	ctx := context.Background()
	id := uuid.New()
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"PINState", "GetLockPIN", "get lock PIN: ", func() error { _, _, _, err := st.PINState(ctx, id); return err }},
		{"SetPIN", "SetLockPIN", "set lock PIN: ", func() error { return st.SetPIN(ctx, id, "h", 4) }},
		{"RemovePIN", "RemoveLockPIN", "remove lock PIN: ", func() error { return st.RemovePIN(ctx, id) }},
		{"MarkPrompted", "MarkLockPINPrompted", "mark lock PIN prompted: ", func() error { return st.MarkPrompted(ctx, id) }},
		{"LockSession", "LockSession", "lock session: ", func() error { _, err := st.LockSession(ctx, id); return err }},
		{"ClaimAttempt", "ClaimUnlockAttempt", "claim unlock attempt: ", func() error { _, _, err := st.ClaimAttempt(ctx, id); return err }},
		{"UnlockSession", "UnlockSession", "unlock session: ", func() error { return st.UnlockSession(ctx, id) }},
		{"SessionState", "GetSession", "get session state: ", func() error { _, _, err := st.SessionState(ctx, id); return err }},
		{"RevokeSession", "RevokeSession", "revoke session: ", func() error { return st.RevokeSession(ctx, id) }},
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
