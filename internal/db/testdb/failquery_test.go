package testdb

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// TestQueryFailerFailsTheNthRunOfTheNamedQuery: an armed failer fails
// exactly the nth execution of the named sqlc query, leaves every other
// statement alone, and disarms itself after that one.
func TestQueryFailerFailsTheNthRunOfTheNamedQuery(t *testing.T) {
	f := &QueryFailer{}
	d := OpenTraced(t, f)
	q := gen.New(d.Pool())
	ctx := context.Background()
	create := func(slug string) error {
		_, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: slug})
		return err
	}

	f.Fail("CreateOrganization", 2)
	if err := create("qf-one"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if _, err := q.ListOrganizationIDs(ctx); err != nil {
		t.Fatalf("another query: %v", err)
	}
	if err := create("qf-two"); !errors.Is(err, context.Canceled) {
		t.Fatalf("second run = %v, want context.Canceled", err)
	}
	if err := create("qf-three"); err != nil {
		t.Fatalf("after the failure the failer is disarmed: %v", err)
	}

	f.Fail("CreateOrganization", 1)
	f.Reset()
	if err := create("qf-four"); err != nil {
		t.Fatalf("after Reset: %v", err)
	}
	ids, err := q.ListOrganizationIDs(ctx)
	if err != nil || len(ids) != 3 {
		t.Fatalf("organizations = %v, %v; want the three that were not failed", ids, err)
	}
}

// TestQueryFailerFailsAnOrgScopedBatch: an org-scoped statement outside a
// transaction travels in a batch (db.DB.Exec); the failer fails that batch
// when it holds the armed query.
func TestQueryFailerFailsAnOrgScopedBatch(t *testing.T) {
	f := &QueryFailer{}
	d := OpenTraced(t, f)
	ctx := context.Background()
	org, err := gen.New(d.Pool()).CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "qf-batch", Name: "qf-batch"})
	if err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org.ID)
	const probe = "-- name: Probe :exec\nSELECT 1"
	f.Fail("Probe", 1)
	if _, err := d.Exec(scoped, probe); !errors.Is(err, context.Canceled) {
		t.Fatalf("armed batch = %v, want context.Canceled", err)
	}
	if _, err := d.Exec(scoped, probe); err != nil {
		t.Fatalf("after the failure: %v", err)
	}
}

// TestQueryFailerInsideATransaction: the armed statement fails inside a
// transaction after an earlier one ran; the rollback succeeds, the earlier
// statement's row is gone, and the pool's connections serve the next
// queries.
func TestQueryFailerInsideATransaction(t *testing.T) {
	f := &QueryFailer{}
	d := OpenTraced(t, f)
	ctx := context.Background()
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	q := gen.New(tx)
	if _, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "qf-tx-first", Name: "first"}); err != nil {
		t.Fatal(err)
	}
	f.Fail("CreateOrganization", 1)
	if _, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "qf-tx-second", Name: "second"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("armed statement = %v, want context.Canceled", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback after the failure: %v", err)
	}
	pool := gen.New(d.Pool())
	for i := range 5 { // more than one connection's worth of reuse
		ids, err := pool.ListOrganizationIDs(ctx)
		if err != nil || len(ids) != 0 {
			t.Fatalf("read %d after the rollback = %v, %v; want no organization", i, ids, err)
		}
	}
	if _, err := pool.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "qf-tx-after", Name: "after"}); err != nil {
		t.Fatalf("a write after the rollback: %v", err)
	}
}

// TestQueryFailerMatchesTheWholeName: a query whose name only begins with
// the armed one is left alone, and the armed one still fails.
func TestQueryFailerMatchesTheWholeName(t *testing.T) {
	f := &QueryFailer{}
	d := OpenTraced(t, f)
	ctx := context.Background()
	f.Fail("Probe", 1)
	if _, err := d.Pool().Exec(ctx, "-- name: ProbeX :exec\nSELECT 1"); err != nil {
		t.Fatalf("ProbeX with Probe armed = %v, want it to run", err)
	}
	if _, err := d.Pool().Exec(ctx, "-- name: Probe :exec\nSELECT 1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Probe = %v, want context.Canceled", err)
	}
}
