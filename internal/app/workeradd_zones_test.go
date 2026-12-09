package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestGenZoneSourceWrapsDatabaseFailures: a failed zone lookup comes back
// wrapped with what it did, the driver's error still reachable.
func TestGenZoneSourceWrapsDatabaseFailures(t *testing.T) {
	d := testdb.Open(t)
	src := genZoneSource{q: gen.New(d.Pool())}
	if rows, err := src.ZonesBySlug(context.Background(), "no-such-org"); err != nil || len(rows) != 0 {
		t.Fatalf("ZonesBySlug of an unknown organization = %v, %v; want none", rows, err)
	}
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := src.ZonesBySlug(dead, "acme")
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "get zones by organization slug: ") {
		t.Fatalf("ZonesBySlug on a cancelled context = %v, want context.Canceled behind %q", err, "get zones by organization slug: ")
	}
}
