package alerts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestExecuteNamesTheFailingStatement: an action of a kind Execute does not
// know is refused; each statement of raising a severity (the raise, its
// event, the voided acknowledgement) fails in turn (testdb.QueryFailer)
// behind its wrap text; the host reads, the forget closes and the sweep
// surface a database failure.
func TestExecuteNamesTheFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	ctx := context.Background()
	org, host := seedHost(t, d)
	st := alerts.NewSQLStore(d)
	now := time.Now().UTC().Truncate(time.Microsecond)

	tx := beginTx(t, d)
	if err := st.Execute(ctx, tx, org, []alerts.Action{{Kind: alerts.ActionOpen, Subject: tuple(host, "cpu", "", "used"), At: now.Add(-time.Hour), Severity: rules.StateWarn}}); err != nil {
		t.Fatal(err)
	}
	open, err := st.OpenForHost(ctx, tx, org, host)
	if err != nil || len(open) != 1 {
		t.Fatalf("open = %+v, %v", open, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	id := open[0].ID

	t.Run("unknown kind", func(t *testing.T) {
		tx := beginTx(t, d)
		defer tx.Rollback(ctx) //nolint:errcheck // nothing to keep
		if err := st.Execute(ctx, tx, org, []alerts.Action{{Kind: "teleport", AlertID: id, At: now}}); err == nil || !strings.Contains(err.Error(), `unrecognised action kind "teleport"`) {
			t.Fatalf("err = %v", err)
		}
	})

	raise := alerts.Action{Kind: alerts.ActionSeverity, AlertID: id, At: now, Severity: rules.StateCrit, VoidsAck: true}
	for _, c := range []struct {
		query string
		nth   int
		want  string
	}{
		{"RaiseAlertSeverity", 1, "raise severity: "},
		{"InsertAlertEvent", 1, "insert severity_raised event: "},
		{"InsertAlertEvent", 2, "insert ack_voided event: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			tx := beginTx(t, d)
			defer tx.Rollback(ctx) //nolint:errcheck // a failed transaction
			failer.Fail(c.query, c.nth)
			defer failer.Reset()
			if err := st.Execute(ctx, tx, org, []alerts.Action{raise}); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	dead, cancel := context.WithCancel(ctx)
	cancel()
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"recently closed", "recently closed alerts for host: ", func() error {
			tx := beginTx(t, d)
			defer tx.Rollback(ctx) //nolint:errcheck // a read
			_, err := st.RecentlyClosedForHost(dead, tx, org, host, now.Add(-time.Hour))
			return err
		}},
		{"open", "open alerts for host: ", func() error {
			tx := beginTx(t, d)
			defer tx.Rollback(ctx) //nolint:errcheck // a read
			_, err := st.OpenForHost(dead, tx, org, host)
			return err
		}},
		{"close forgotten", "close forgotten alerts: ", func() error {
			tx := beginTx(t, d)
			defer tx.Rollback(ctx) //nolint:errcheck // nothing to keep
			_, err := st.CloseForgotten(dead, tx, org, host, "cpu", "", now)
			return err
		}},
		{"close forgotten metric", "close forgotten metric alerts: ", func() error {
			tx := beginTx(t, d)
			defer tx.Rollback(ctx) //nolint:errcheck // nothing to keep
			_, err := st.CloseForgottenMetric(dead, tx, org, host, "cpu", "", "used", now)
			return err
		}},
		{"sweep", "begin sweep: ", func() error { _, err := st.Sweep(dead, now); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	t.Run("sweep statement", func(t *testing.T) {
		failer.Fail("SweepStaleAlerts", 1)
		defer failer.Reset()
		if _, err := st.Sweep(ctx, now); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "sweep stale alerts: ") {
			t.Fatalf("err = %v", err)
		}
	})

	tx = beginTx(t, d)
	still, err := st.OpenForHost(ctx, tx, org, host)
	_ = tx.Rollback(ctx)
	if err != nil || len(still) != 1 || still[0].Severity != rules.StateWarn {
		t.Fatalf("alert after the failures = %+v, %v; want it open at warn", still, err)
	}
}
