package orgsecrets_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/orgsecrets"
)

// TestSQLStoreWrapsDatabaseFailures fails each statement of the store in
// turn (testdb.QueryFailer): the failure comes back wrapped with what the
// store did, the driver's error still reachable.
func TestSQLStoreWrapsDatabaseFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	st := orgsecrets.NewSQLStore(testdb.OpenTraced(t, failer))
	ctx := context.Background()
	org, now := uuid.New(), time.Now()
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"Upsert", "UpsertOrgSecret", "upsert organization secret: ", func() error { _, _, err := st.Upsert(ctx, org, "n", []byte("s"), nil, now); return err }},
		{"Insert", "InsertOrgSecret", "insert organization secret: ", func() error { _, _, err := st.Insert(ctx, org, "n", []byte("s"), nil, now); return err }},
		{"List", "ListOrgSecrets", "list organization secrets: ", func() error { _, err := st.List(ctx, org); return err }},
		{"Exists", "OrgSecretExists", "check organization secret: ", func() error { _, err := st.Exists(ctx, org, "n"); return err }},
		{"Sealed", "GetOrgSecretSealed", "get sealed secret: ", func() error { _, err := st.Sealed(ctx, org, "n"); return err }},
		{"Delete", "DeleteOrgSecret", "delete organization secret: ", func() error { _, err := st.Delete(ctx, org, "n"); return err }},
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
