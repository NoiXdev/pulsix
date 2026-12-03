package virt_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/virt"
)

// TestSQLStoreSurfacesDatabaseFailures: every read and the inventory
// write hand a database failure back, named, instead of an empty answer.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	s := virt.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"Lock", "lock virt: ", func() error { return s.Lock(dead, org) }},
		{"HasGuests", "virt guests: ", func() error { _, err := s.HasGuests(dead, org); return err }},
		{"ListClusters", "list clusters: ", func() error { _, err := s.ListClusters(dead, org); return err }},
		{"Cluster", "get cluster: ", func() error { _, err := s.Cluster(dead, org, id); return err }},
		{"HostNode", "get node: ", func() error { _, err := s.HostNode(dead, org, id); return err }},
		{"HostMatches", "list host matches: ", func() error { _, _, err := s.HostMatches(dead, org, id); return err }},
		{"PVEVersion", "pve version: ", func() error { _, err := s.PVEVersion(dead, org, id); return err }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}
