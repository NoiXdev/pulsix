package hosts_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestHostWriteSurvivesADatabaseFailureAtEveryStep fails each statement of
// writing a host with its tags and jump host in turn
// (testdb.QueryFailer.Sweep): it is created through a jump host with a
// manual tag, then moved to another jump host with other tags. Each run is
// a fresh organization; every failed statement fails the write with the
// cause, and a failed create leaves no host behind.
func TestHostWriteSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	store := hosts.NewSQLStore(d)
	n := 0
	var org uuid.UUID
	var h hosts.Host
	var created bool
	steps := failer.Sweep(t, func() func() error {
		n++
		created = false
		org = seedOrg(t, q, "hostwrite-sweep-"+strconv.Itoa(n))
		zone := seedZone(t, store, org, "fra")
		first, second := seedBastion(t, q, org, "edge-1"), seedBastion(t, q, org, "edge-2")
		h = hosts.Host{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone.ID, Name: "web-sweep", Facts: map[string]any{}}
		return func() error {
			c, err := store.CreateHostWith(ctx, h, hosts.HostExtras{
				Jump: &hosts.Jump{Mode: hosts.JumpModeExplicit, BastionID: &first}, Tags: manualTags("role", "web"),
			})
			if err != nil {
				return err
			}
			created = true
			c.Name = "web-sweep-2"
			_, err = store.UpdateHostWith(ctx, c, hosts.HostExtras{
				Jump: &hosts.Jump{Mode: hosts.JumpModeExplicit, BastionID: &second}, Tags: manualTags("role", "db", "tier", "1"),
			})
			return err
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		if !created {
			if _, gerr := store.GetHost(ctx, org, h.ID); !errors.Is(gerr, hosts.ErrNotFound) {
				t.Errorf("step %d failed (%.80s) in the create, yet the host exists: %v", step, failer.FailedSQL(), gerr)
			}
		}
	})
	if steps < 6 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
