package incidents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/incidents"
)

// TestSQLStoreSurfacesDatabaseFailures: every call hands a database
// failure back, named, instead of an empty answer or a not-found.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	s := incidents.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ids := []uuid.UUID{id}
	now := time.Now()
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{"Lock", "lock incident: ", func() error { return s.Lock(dead, org, id) }},
		{"Create", "create incident: ", func() error { return s.Create(dead, incidents.Incident{ID: id, OrgID: org}) }},
		{"Get", "get incident: ", func() error { _, err := s.Get(dead, org, id); return err }},
		{"List", "list incidents: ", func() error { _, err := s.List(dead, org, incidents.Filter{}, 10); return err }},
		{"SetSettings", "update incident: ", func() error { return s.SetSettings(dead, org, id, "t", "", now) }},
		{"SetStatus", "set incident status: ", func() error { return s.SetStatus(dead, org, id, "", nil, now) }},
		{"Delete", "delete incident: ", func() error { return s.Delete(dead, org, id) }},
		{"SetLinks", "delete incident pages: ", func() error { return s.SetLinks(dead, org, id, ids, ids) }},
		{"ComponentPages", "list component pages: ", func() error { _, err := s.ComponentPages(dead, org, ids); return err }},
		{"InsertUpdate", "insert incident update: ", func() error {
			return s.InsertUpdate(dead, org, incidents.Update{ID: id, IncidentID: id})
		}},
		{"Updates", "list incident updates: ", func() error { _, err := s.Updates(dead, org, ids); return err }},
		{"EditUpdate", "edit incident update: ", func() error { return s.EditUpdate(dead, org, incidents.Update{ID: id, IncidentID: id}) }},
		{"DeleteUpdate", "delete incident update: ", func() error { return s.DeleteUpdate(dead, org, id, id) }},
		{"ComponentsForTargets", "list components for targets: ", func() error {
			_, err := s.ComponentsForTargets(dead, org, ids, ids)
			return err
		}},
		{"AlertHost", "read alert host: ", func() error { _, err := s.AlertHost(dead, org, id); return err }},
		{"PageIncidents", "list open incident impacts: ", func() error {
			_, err := s.PageIncidents(dead, org, id, incidents.PageQuery{PastSince: now, TimelineSince: now})
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}
