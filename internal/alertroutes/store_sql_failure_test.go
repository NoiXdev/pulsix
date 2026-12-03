package alertroutes_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestStoreRejectsAnUnknownCluster: a route scoped to a cluster that does
// not exist in the organization is refused as invalid input, not a 500.
func TestStoreRejectsAnUnknownCluster(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d)
	ch := seedChannel(t, d, org)
	missing := uuid.Must(uuid.NewV7())
	_, err := alertroutes.NewSQLStore(d).Create(context.Background(), org, uuid.New(), alertroutes.Input{
		Name: "cluster", Enabled: true, Scope: alertroutes.ScopeCluster, ScopeID: &missing,
		Severities: []rules.State{rules.StateCrit}, Events: []alerts.EventKind{alerts.EventOpened}, Channels: []uuid.UUID{ch},
	}, time.Now())
	if !errors.Is(err, alertroutes.ErrInvalidInput) || !strings.Contains(err.Error(), "does not exist in this organization") {
		t.Fatalf("Create() error = %v, want ErrInvalidInput naming a missing reference", err)
	}
}

// TestStoreSurfacesDatabaseFailures: every call hands a database failure
// back instead of an empty list or a half-written route.
func TestStoreSurfacesDatabaseFailures(t *testing.T) {
	s := alertroutes.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	in := alertroutes.Input{Name: "x", Scope: alertroutes.ScopeOrg}
	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"Create", "begin create route: ", func() error { _, err := s.Create(dead, org, id, in, time.Now()); return err }},
		{"Update", "begin update route: ", func() error { _, err := s.Update(dead, org, id, 1, in, time.Now()); return err }},
		{"Get", "get route: ", func() error { _, err := s.Get(dead, org, id); return err }},
		{"List", "list routes: ", func() error { _, err := s.List(dead, org); return err }},
		{"Delete", "delete route: ", func() error { return s.Delete(dead, org, id) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
