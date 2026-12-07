package hosts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestHostKeySQLStoreSurfacesDatabaseFailures: every host-key and
// connection-test store call hands a database failure back, wrapped with
// what it did, rather than an empty answer or a not-found.
func TestHostKeySQLStoreSurfacesDatabaseFailures(t *testing.T) {
	store := hosts.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ids := []uuid.UUID{id}
	const fp = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"ListOrgIDs", "list organizations: ", func() error { _, err := store.ListOrgIDs(dead); return err }},
		{"SetHostKeyPin", "pin host key: ", func() error { return store.SetHostKeyPin(dead, org, id, fp, "") }},
		{"ClearHostKeyPin", "clear host key pin: ", func() error { return store.ClearHostKeyPin(dead, org, id) }},
		{"BackfillHostKeyPin", "backfill host key: ", func() error { return store.BackfillHostKeyPin(dead, org, id, fp, "k") }},
		{"ListPinnedKeys", "list pinned host keys: ", func() error { _, err := store.ListPinnedKeys(dead, org, ids); return err }},
		{"ListChangedKeys", "list changed host keys: ", func() error { _, err := store.ListChangedKeys(dead, org, ids); return err }},
		{"CreateHostTest", "record connection test: ", func() error {
			return store.CreateHostTest(dead, hosts.HostTest{ID: id, OrgID: org, HostID: id, At: time.Now()})
		}},
		{"LatestHostTest", "get latest connection test: ", func() error { _, err := store.LatestHostTest(dead, org, id); return err }},
		{"ListHostsDueForTest", "list hosts due for a test: ", func() error {
			_, err := store.ListHostsDueForTest(dead, org, time.Now())
			return err
		}},
		{"SetBastionKeyPin", "pin jump host key: ", func() error { return store.SetBastionKeyPin(dead, org, id, fp, "") }},
		{"ClearBastionKeyPin", "clear jump host key pin: ", func() error { return store.ClearBastionKeyPin(dead, org, id) }},
		{"BackfillBastionKeyPin", "backfill jump host key: ", func() error { return store.BackfillBastionKeyPin(dead, org, id, fp, "k") }},
		{"ListPinnedBastionKeys", "list pinned jump host keys: ", func() error {
			_, err := store.ListPinnedBastionKeys(dead, org, ids)
			return err
		}},
		{"ListChangedBastionKeys", "list changed jump host keys: ", func() error {
			_, err := store.ListChangedBastionKeys(dead, org, ids)
			return err
		}},
		{"ListLatestBastionObservations", "list jump host observations: ", func() error {
			_, err := store.ListLatestBastionObservations(dead, org, ids)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
}
