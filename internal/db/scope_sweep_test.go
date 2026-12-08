package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestScopedTransactionsReportAFailureAtEveryStep fails each statement of
// the scoped transaction helpers in turn (testdb.QueryFailer.SweepEach):
// the begin, the organization binding, the statement and the commit of a
// read transaction, a write transaction, an instance transaction, an
// org-scoped multi-row query and an org-scoped single statement. Each
// failure reaches the caller with its cause, and a clean run reads what it
// wrote.
func TestScopedTransactionsReportAFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org, _ := seedTwoOrgs(t, d)
	scoped := db.WithOrgScope(context.Background(), org)
	count := func(ctx context.Context) error {
		var n int
		return d.QueryRow(ctx, `SELECT count(*) FROM zones`).Scan(&n)
	}
	steps := failer.SweepEach(t, map[string]func() error{
		"read transaction": func() error {
			return d.WithReadTx(context.Background(), org, count)
		},
		"write transaction": func() error {
			return d.WithWriteTx(context.Background(), org, func(ctx context.Context) error {
				_, err := d.Exec(ctx, `SELECT set_config('application_name', 'sweep', true)`)
				return err
			})
		},
		"instance transaction": func() error {
			return d.WithInstanceTx(context.Background(), count)
		},
		"scoped query": func() error {
			rows, err := d.Query(scoped, `SELECT current_setting('pulsix.org_id')::uuid FROM generate_series(1, 2)`)
			if err != nil {
				return err
			}
			var ids []uuid.UUID
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				ids = append(ids, id)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if len(ids) != 2 || ids[0] != org || ids[1] != org {
				return errors.New("the scoped query ran outside its organization")
			}
			return nil
		},
		"scoped statement": func() error {
			_, err := d.Exec(scoped, `SELECT 1`)
			return err
		},
	})
	for name, n := range steps {
		if n < 3 {
			t.Errorf("%s ran %d statements; the scenario broke", name, n)
		}
	}
}

// TestExecWithoutAnOrganizationRunsOnThePool: a statement outside any
// organization scope or bound transaction runs on the pool as it is.
func TestExecWithoutAnOrganizationRunsOnThePool(t *testing.T) {
	d := testdb.Open(t)
	tag, err := d.Exec(context.Background(), `SELECT 1`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("Exec = %v, %v", tag, err)
	}
}
