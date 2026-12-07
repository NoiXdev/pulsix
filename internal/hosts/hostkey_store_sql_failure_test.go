package hosts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestHostKeySQLStoreSurfacesDatabaseFailures: every host-key and
// connection-test store call hands a database failure back rather than an
// empty answer or a not-found. These methods return the driver's error
// unwrapped (backlog 7.128), so the rows check errors.Is only.
func TestHostKeySQLStoreSurfacesDatabaseFailures(t *testing.T) {
	store := hosts.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ids := []uuid.UUID{id}
	const fp = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for name, call := range map[string]func() error{
		"ListOrgIDs":         func() error { _, err := store.ListOrgIDs(dead); return err },
		"SetHostKeyPin":      func() error { return store.SetHostKeyPin(dead, org, id, fp, "") },
		"ClearHostKeyPin":    func() error { return store.ClearHostKeyPin(dead, org, id) },
		"BackfillHostKeyPin": func() error { return store.BackfillHostKeyPin(dead, org, id, fp, "k") },
		"ListPinnedKeys":     func() error { _, err := store.ListPinnedKeys(dead, org, ids); return err },
		"ListChangedKeys":    func() error { _, err := store.ListChangedKeys(dead, org, ids); return err },
		"CreateHostTest": func() error {
			return store.CreateHostTest(dead, hosts.HostTest{ID: id, OrgID: org, HostID: id, At: time.Now()})
		},
		"LatestHostTest":        func() error { _, err := store.LatestHostTest(dead, org, id); return err },
		"ListHostsDueForTest":   func() error { _, err := store.ListHostsDueForTest(dead, org, time.Now()); return err },
		"SetBastionKeyPin":      func() error { return store.SetBastionKeyPin(dead, org, id, fp, "") },
		"ClearBastionKeyPin":    func() error { return store.ClearBastionKeyPin(dead, org, id) },
		"BackfillBastionKeyPin": func() error { return store.BackfillBastionKeyPin(dead, org, id, fp, "k") },
		"ListPinnedBastionKeys": func() error { _, err := store.ListPinnedBastionKeys(dead, org, ids); return err },
		"ListChangedBastionKeys": func() error {
			_, err := store.ListChangedBastionKeys(dead, org, ids)
			return err
		},
		"ListLatestBastionObservations": func() error {
			_, err := store.ListLatestBastionObservations(dead, org, ids)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		})
	}
}
