package alertroutes_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestPendingEventsNameTheVantage (backlog 3.77, R9): an event of a
// per-vantage alert carries its vantage and, for an agent, the agent
// host's current name, on both of the follower's passes' shared read; a
// manager alert carries no name and a combined one neither.
func TestPendingEventsNameTheVantage(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	org := seedOrg(t, d)
	host := seedHost(t, d, org)
	agent := seedHost(t, d, org)
	var agentName string
	if err := d.Pool().QueryRow(ctx, `SELECT name FROM hosts WHERE id = $1`, agent).Scan(&agentName); err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID][2]string{}
	for _, v := range []string{"", "manager", agent.String()} {
		var id uuid.UUID
		if err := d.Pool().QueryRow(ctx, `
			INSERT INTO alerts (org_id, host_id, scope, check_key, metric, vantage, opened_at, severity, peak_severity, severity_changed_at)
			VALUES ($1, $2, 'tuple', 'web', 'http.response_ms', $3, now(), 'warn', 'warn', now()) RETURNING id`,
			org, host, v).Scan(&id); err != nil {
			t.Fatal(err)
		}
		seedAlertEvent(t, d, org, id, "opened")
		name := ""
		if v == agent.String() {
			name = agentName
		}
		want[id] = [2]string{v, name}
	}

	tx := beginTx(t, d)
	got, err := alertroutes.NewSQLStore(d).UndecidedEvents(ctx, tx, org, 100)
	if err != nil || len(got) != 3 {
		t.Fatalf("UndecidedEvents = %d, %v; want three", len(got), err)
	}
	for _, ev := range got {
		if w := want[ev.AlertID]; ev.Vantage != w[0] || ev.VantageName != w[1] {
			t.Errorf("event of alert %s: vantage %q name %q, want %q %q", ev.AlertID, ev.Vantage, ev.VantageName, w[0], w[1])
		}
	}
}
