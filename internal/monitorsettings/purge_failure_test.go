package monitorsettings_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/monitorsettings"
)

// TestPurgeStoreSurfacesDatabaseFailures: the retention purge's reads and
// its batch delete hand a database failure back, named; an unknown table
// is refused before any statement, and no bound at all lists nothing.
func TestPurgeStoreSurfacesDatabaseFailures(t *testing.T) {
	s := monitorsettings.NewPurgeSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	org := uuid.Must(uuid.NewV7())
	now := time.Now()
	r := monitorsettings.TimeRange{Start: now.Add(-time.Hour), End: now}
	for _, tc := range []struct {
		name, wantMsg string
		call          func() error
	}{
		{"OrgsWithShorterRetention", "list organizations with a shorter retention: ", func() error {
			_, err := s.OrgsWithShorterRetention(dead, 30)
			return err
		}},
		{"RetentionChoice", "read the retention choice: ", func() error { _, err := s.RetentionChoice(dead, org); return err }},
		{"ChunkRanges", "list check_samples chunks: ", func() error {
			_, err := s.ChunkRanges(dead, monitorsettings.TableCheckSamples, now)
			return err
		}},
		{"DeleteBatch", "delete check_samples batch: ", func() error {
			_, err := s.DeleteBatch(dead, monitorsettings.TableCheckSamples, org, r, 10)
			return err
		}},
	} {
		if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("%s = %v, want the failure named %q", tc.name, err, tc.wantMsg)
		}
	}
	if _, err := s.ChunkRanges(context.Background(), "users", now); err == nil || !strings.Contains(err.Error(), `unknown table "users"`) {
		t.Errorf("ChunkRanges of another table = %v", err)
	}
	if got, err := s.OrgsWithShorterRetention(dead, 0); err != nil || got != nil {
		t.Errorf("OrgsWithShorterRetention(0) = %v, %v; want nothing without a statement", got, err)
	}
}
