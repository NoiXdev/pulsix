package alerts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/paging"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestSQLStoreSortedPagesOrderTheAlerts: a page sorted by anything but
// newest-opened-first comes from the sorted query and is in that order;
// the total counts every match.
func TestSQLStoreSortedPagesOrderTheAlerts(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	org, host := seedHost(t, d)
	st := alerts.NewSQLStore(d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tx := beginTx(t, d)
	if err := st.Execute(ctx, tx, org, []alerts.Action{
		{Kind: alerts.ActionOpen, Subject: tuple(host, "cpu", "", "old-warn"), At: now.Add(-3 * time.Hour), Severity: rules.StateWarn},
		{Kind: alerts.ActionOpen, Subject: tuple(host, "cpu", "", "new-crit"), At: now.Add(-time.Hour), Severity: rules.StateCrit},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	metrics := func(sort string, desc bool) []string {
		t.Helper()
		rows, total, err := st.ListAlertsPage(ctx, org, alerts.Filter{}, alerts.MuteQuery{Now: now}, paging.Page{Number: 1, Size: 10, Sort: sort, Desc: desc})
		if err != nil || total != 2 {
			t.Fatalf("sort %s: %d rows, total %d, %v", sort, len(rows), total, err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.Subject.Metric)
		}
		return out
	}
	if got := metrics(alerts.SortOpened, false); strings.Join(got, ",") != "old-warn,new-crit" {
		t.Fatalf("oldest first = %v", got)
	}
	if got := metrics(alerts.SortPeak, true); got[0] != "new-crit" {
		t.Fatalf("worst first = %v", got)
	}
	if got := metrics(alerts.SortPeak, false); got[0] != "old-warn" {
		t.Fatalf("mildest first = %v", got)
	}
}

// TestSQLStoreReadsSurfaceFailures: the alert reads hand a database
// failure back behind their own wrap text; the count after a page that
// was read fails on its own (testdb.QueryFailer).
func TestSQLStoreReadsSurfaceFailures(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := alerts.NewSQLStore(d)
	org, host := seedHost(t, d)
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	id := uuid.Must(uuid.NewV7())
	now := time.Now()
	page := func(sort string, desc bool) paging.Page {
		return paging.Page{Number: 1, Size: 10, Sort: sort, Desc: desc}
	}
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"GetAlert", "get alert: ", func() error { _, err := st.GetAlert(dead, org, id); return err }},
		{"OpenAlertIDs", "open alert ids: ", func() error { _, err := st.OpenAlertIDs(dead, org, []uuid.UUID{id}); return err }},
		{"ListAlerts", "list alerts: ", func() error { _, _, err := st.ListAlerts(dead, org, alerts.Filter{}, "", 10); return err }},
		{"ListAlertsPage newest", "list alerts page: ", func() error {
			_, _, err := st.ListAlertsPage(dead, org, alerts.Filter{}, alerts.MuteQuery{Now: now}, page(alerts.SortOpened, true))
			return err
		}},
		{"ListAlertsPage sorted", "list alerts page: ", func() error {
			_, _, err := st.ListAlertsPage(dead, org, alerts.Filter{}, alerts.MuteQuery{Now: now}, page(alerts.SortHost, false))
			return err
		}},
		{"OpenAlertHostIDs", "open alert host ids: ", func() error { _, err := st.OpenAlertHostIDs(dead, org); return err }},
		{"Events", "list alert events: ", func() error { _, err := st.Events(dead, org, id); return err }},
		{"StateChanges", "list state changes: ", func() error {
			_, err := st.StateChanges(dead, org, tuple(host, "cpu", "", "m"), now.Add(-time.Hour), now)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	t.Run("CountAlerts", func(t *testing.T) {
		failer.Fail("CountAlerts", 1)
		defer failer.Reset()
		_, _, err := st.ListAlertsPage(context.Background(), org, alerts.Filter{}, alerts.MuteQuery{Now: now}, page(alerts.SortOpened, true))
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "count alerts: ") {
			t.Fatalf("err = %v", err)
		}
	})
}
