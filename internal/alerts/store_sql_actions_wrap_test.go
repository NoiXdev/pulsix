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
	"github.com/noixdev/pulsix/internal/rules"
)

// TestActionEventWritesNameTheEvent fails the event write behind each
// person's action on an alert in turn (testdb.QueryFailer): the failure
// comes back behind the text naming the event, the cause reachable.
func TestActionEventWritesNameTheEvent(t *testing.T) {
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
	id, actor := open[0].ID, uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'actor')`, actor, actor.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour)
	// Unsnooze needs a snooze to lift.
	if err := st.Snooze(ctx, org, id, actor, &until, false, now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"acknowledge", "record acknowledged event: ", func() error { return st.Acknowledge(ctx, org, id, actor, "n", now) }},
		{"snooze", "record snoozed event: ", func() error { return st.Snooze(ctx, org, id, actor, &until, false, now) }},
		{"unsnooze", "record unsnoozed event: ", func() error { return st.Unsnooze(ctx, org, id, actor, now) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			failer.Fail("InsertAlertActorEvent", 1)
			defer failer.Reset()
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
}
