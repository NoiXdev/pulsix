package testdb

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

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
