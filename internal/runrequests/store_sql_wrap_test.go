package runrequests_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// TestSQLStoreWrapsDatabaseFailures fails the statement behind each write
// of the store in turn (testdb.QueryFailer): the failure comes back wrapped
// with what the store did, the driver's error still reachable.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	store := runrequests.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	org, id := uuid.New(), uuid.New()
	req := runrequests.Request{ID: id, OrgID: org, Kind: runrequests.KindRun, CreatedAt: time.Now()}
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"Insert", "InsertRunRequest", "insert run request: ", func() error { return store.Insert(ctx, req) }},
		{"Decide", "DecideRunRequest", "decide run request: ", func() error {
			_, err := store.Decide(ctx, org, id, runrequests.StatusRejected, id, time.Now(), "", jobs.ApprovedRun{}, nil)
			return err
		}},
		{"RevertToPending", "RevertRunRequest", "revert run request to pending: ", func() error { return store.RevertToPending(ctx, org, id) }},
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
