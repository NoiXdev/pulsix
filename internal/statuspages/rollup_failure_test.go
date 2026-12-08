package statuspages_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestRollupStoreSurfacesDatabaseFailures: the roll-up's reads and writes
// hand a database failure back, named, instead of an empty answer.
func TestRollupStoreSurfacesDatabaseFailures(t *testing.T) {
	s := statuspages.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org, comp := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, tc := range []struct {
		name, wantMsg string
		call          func() error
	}{
		{"RollupComponents", "list status components for the roll-up: ", func() error { _, err := s.RollupComponents(dead); return err }},
		{"Now", "read the database clock: ", func() error { _, err := s.Now(dead); return err }},
		{"LastRolledUp", "read the roll-up's last instants: ", func() error { _, err := s.LastRolledUp(dead, org, []uuid.UUID{comp}); return err }},
		{"AddSeconds", "begin org-scoped transaction: ", func() error {
			return s.AddSeconds(dead, org, []statuspages.DayAdd{{ComponentID: comp, Day: time.Now()}})
		}},
		{"PruneDays", "delete old status component days: ", func() error { _, err := s.PruneDays(dead, time.Now()); return err }},
	} {
		if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("%s = %v, want the failure named %q", tc.name, err, tc.wantMsg)
		}
	}
	if got, err := s.LastRolledUp(dead, org, nil); err != nil || len(got) != 0 {
		t.Fatalf("LastRolledUp of no component = %v, %v; want an empty answer without a statement", got, err)
	}
}
