package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestCommitFailuresAreNamed fails each statement of an org-scoped
// transaction, of a read transaction and of a savepoint inside a write
// transaction in turn (testdb.QueryFailer.Sweep). A failed COMMIT or
// RELEASE comes back behind the text naming it, with the cause reachable.
func TestCommitFailuresAreNamed(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org, _ := seedTwoOrgs(t, d)
	// The transaction runs one statement, so its COMMIT is a step the sweep
	// reaches.
	count := func(ctx context.Context) error {
		var n int
		return d.QueryRow(ctx, `SELECT count(*) FROM zones`).Scan(&n)
	}
	for _, tt := range []struct {
		name, want string
		op         func() error
	}{
		{"org-scoped", "commit org-scoped transaction: ", func() error {
			return d.WithOrg(context.Background(), org, func(pgx.Tx) error {
				var n int
				return d.QueryRow(db.WithOrgScope(context.Background(), org), `SELECT count(*) FROM zones`).Scan(&n)
			})
		}},
		{"read", "commit read transaction: ", func() error { return d.WithReadTx(context.Background(), org, count) }},
		{"savepoint", "release savepoint: ", func() error {
			return d.WithWriteTx(context.Background(), org, func(ctx context.Context) error {
				return d.WithOrg(ctx, org, func(pgx.Tx) error { return nil })
			})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			seen := false
			failer.Sweep(t, func() func() error { return tt.op }, func(step int, err error) {
				if errors.Is(err, context.Canceled) && strings.HasPrefix(err.Error(), tt.want) {
					seen = true
				}
			})
			if !seen {
				t.Fatalf("no failed step came back behind %q", tt.want)
			}
		})
	}
}
