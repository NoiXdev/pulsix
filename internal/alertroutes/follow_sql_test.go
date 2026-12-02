// The error paths of follow_sql.go's two reads. Without these the file's
// coverage depended on whether some other test happened to cancel a tick
// mid-read, and read 75 % on one run and 87.5 % on the next — on both sides
// of the per-file floor (backlog 7.126).
package alertroutes_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

func TestStoreFollowReadsWrapTheirErrors(t *testing.T) {
	d := testdb.Open(t)
	s := alertroutes.NewSQLStore(d)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.ListOrgIDs(cancelled); err == nil || !strings.Contains(err.Error(), "list organizations") {
		t.Fatalf("ListOrgIDs on a cancelled context: err = %v, want it wrapped as list organizations", err)
	}

	ctx := context.Background()
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	missing := uuid.New()
	if _, _, err := s.OrgContext(ctx, tx, missing); err == nil || !strings.Contains(err.Error(), "get organization "+missing.String()) {
		t.Fatalf("OrgContext of an unknown organization: err = %v, want it wrapped as get organization", err)
	}
}
