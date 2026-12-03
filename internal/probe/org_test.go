package probe_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/probe"
)

// TestOrgTravelsWithTheContext: the organization a probe runs for is the
// one WithOrg set, the nil organization without one, and the innermost
// wins.
func TestOrgTravelsWithTheContext(t *testing.T) {
	if got := probe.OrgFrom(context.Background()); got != uuid.Nil {
		t.Fatalf("OrgFrom(no org) = %v; want the nil organization", got)
	}
	a, b := uuid.New(), uuid.New()
	ctx := probe.WithOrg(context.Background(), a)
	if got := probe.OrgFrom(ctx); got != a {
		t.Fatalf("OrgFrom = %v; want %v", got, a)
	}
	if got := probe.OrgFrom(probe.WithOrg(ctx, b)); got != b {
		t.Fatalf("OrgFrom(inner) = %v; want %v", got, b)
	}
}
