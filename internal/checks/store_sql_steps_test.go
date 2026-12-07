package checks_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestRecordObservationsNamesTheFailingStep: each statement of recording a
// host's new tuple fails in turn (testdb.QueryFailer); the whole batch
// fails behind that statement's wrap text and nothing is current
// afterwards. The host reads surface a database failure the same way.
func TestRecordObservationsNamesTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org := seedOrg(t, d, "checks-record-steps")
	host := seedHost(t, d, org, "record-steps-host")
	scoped := db.WithOrgScope(ctx, org)
	s := checks.NewSQLStore(d)
	now := time.Now().UTC().Truncate(time.Second)
	obs := []checks.Observation{{HostID: host, CheckKey: "cpu", Metric: "used_pct", At: now, Value: f64(42)}}

	for _, c := range []struct{ query, want string }{
		{"HostsExisting", "check existing hosts: "},
		{"UpdateCheckCurrent", "update check current: "},
		{"CountCheckCurrentForHost", "count check current: "},
		{"UpsertCheckCurrent", "upsert check current: "},
		{"InsertCheckSample", "insert check sample: "},
		{"MarkHostDirty", "mark host dirty: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			_, err := s.RecordObservations(scoped, org, obs)
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	cur, err := s.CurrentForHost(scoped, org, host)
	if err != nil || len(cur) != 0 {
		t.Fatalf("current after the failures = %+v, %v; want nothing", cur, err)
	}

	dead, cancel := context.WithCancel(scoped)
	cancel()
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"CurrentForHost", "list check current: ", func() error { _, err := s.CurrentForHost(dead, org, host); return err }},
		{"SeriesForHost", "series for host: ", func() error {
			_, err := s.SeriesForHost(dead, org, host, "cpu", "", "used_pct", now.Add(-time.Hour), now, 10)
			return err
		}},
		{"ResolveGeneration", "read resolve generation: ", func() error { _, err := s.ResolveGeneration(dead, org); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	if _, err := s.ResolveGeneration(scoped, uuid.New()); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("generation of an unknown organization: %v, want ErrNotFound", err)
	}
}
