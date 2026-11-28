package alerts_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/paging"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestAWindowOnTheProbingAgentMutesItsVantageAlerts (backlog 3.77 R14,
// fix round 1, finding 6): a maintenance window on the probing agent's own
// host mutes the per-vantage alerts it raises on other hosts — the fault
// is most likely at the probing point — in the row's label, in the list's
// muted filter and for the notification follower's lookup (WindowsFor). The
// target's combined alert and the manager's vantage alert stay unmuted.
func TestAWindowOnTheProbingAgentMutesItsVantageAlerts(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d)
	agent := seedProbeAgent(t, d, org, host, "probe-fra")
	st := alerts.NewSQLStore(d)
	svc := alerts.NewService(st, time.Now)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)

	subject := func(v string) alerts.Subject {
		return alerts.Subject{HostID: host, Scope: alerts.ScopeTuple, CheckKey: "web", Metric: "http.response_ms", Vantage: v}
	}
	tx := beginTx(t, d)
	for _, v := range []string{"", "manager", agent.String()} {
		if err := st.Execute(ctx, tx, org, []alerts.Action{{Kind: alerts.ActionOpen, Subject: subject(v), At: at, Severity: rules.StateWarn}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, host_id, starts_at, ends_at)
		VALUES ($1, $2, 'site work', 'host', $3, now() - interval '1 hour', now() + interval '1 hour')`,
		uuid.Must(uuid.NewV7()), org, agent); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	windows, err := st.WindowsFor(ctx, org, subject(agent.String()).MuteTarget(), time.Now())
	if err != nil || len(windows) != 1 {
		t.Fatalf("windows of the agent's vantage alert = %d, %v; want the agent's window", len(windows), err)
	}
	if windows, err = st.WindowsFor(ctx, org, subject("").MuteTarget(), time.Now()); err != nil || len(windows) != 0 {
		t.Fatalf("windows of the combined alert = %d, %v; want none", len(windows), err)
	}

	views, _, err := svc.List(ctx, org, alerts.Filter{}, "", 10)
	if err != nil || len(views) != 3 {
		t.Fatalf("List = %d, %v", len(views), err)
	}
	for _, v := range views {
		want := v.Subject.Vantage == agent.String()
		if v.Suppression.Muted != want || (want && v.Suppression.Reason != alerts.MuteMaintenance) {
			t.Errorf("alert of vantage %q: suppression %+v, want muted %v", v.Subject.Vantage, v.Suppression, want)
		}
	}
	yes, no := true, false
	page := paging.Page{Number: 1, Size: 10, Sort: "opened", Desc: true}
	muted, total, err := svc.ListPage(ctx, org, alerts.Filter{Muted: &yes}, page)
	if err != nil || total != 1 || muted[0].Subject.Vantage != agent.String() {
		t.Fatalf("muted page = %d (%v), want the agent's vantage alert alone", total, err)
	}
	if _, total, err = svc.ListPage(ctx, org, alerts.Filter{Muted: &no}, page); err != nil || total != 2 {
		t.Fatalf("unmuted page = %d (%v), want the combined and the manager's", total, err)
	}
}

// TestTheProbingAgentsWindowsReachTheEscalationAndItsGroups (R14, fix
// round 2, B): the escalation anchor of a per-vantage alert counts the
// end of a window on the probing agent's host (LatestCoverageEnd), and a
// window on an inventory group the agent is in mutes it like one on the
// agent itself; neither reaches the target's combined alert.
func TestTheProbingAgentsWindowsReachTheEscalationAndItsGroups(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d)
	agent := seedProbeAgent(t, d, org, host, "probe-fra")
	st := alerts.NewSQLStore(d)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	vantage := alerts.Subject{HostID: host, Scope: alerts.ScopeTuple, CheckKey: "web", Metric: "http.response_ms", Vantage: agent.String()}
	combined := vantage
	combined.Vantage = ""

	ended := now.Add(-30 * time.Minute)
	if _, err := d.Pool().Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, host_id, starts_at, ends_at, created_at)
		VALUES ($1, $2, 'site work', 'host', $3, $4, $5, $6)`,
		uuid.Must(uuid.NewV7()), org, agent, now.Add(-2*time.Hour), ended, now.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	end, ok, err := st.LatestCoverageEnd(ctx, org, vantage.MuteTarget(), now.Add(-time.Hour), now)
	if err != nil || !ok || !end.Equal(ended) {
		t.Fatalf("LatestCoverageEnd of the vantage alert = %s, %v, %v; want the agent window's end %s", end, ok, err, ended)
	}
	if _, ok, err := st.LatestCoverageEnd(ctx, org, combined.MuteTarget(), now.Add(-time.Hour), now); err != nil || ok {
		t.Fatalf("LatestCoverageEnd of the combined alert = %v, %v; want none", ok, err)
	}

	group := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO inventory_groups (id, org_id, name) VALUES ($1, $2, 'site-fra')`, group, org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO inventory_memberships (group_id, host_id, org_id) VALUES ($1, $2, $3)`, group, agent, org); err != nil {
		t.Fatal(err)
	}
	groupWindow := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, group_id, starts_at, ends_at)
		VALUES ($1, $2, 'site network', 'inventory_group', $3, now() - interval '1 hour', now() + interval '1 hour')`,
		groupWindow, org, group); err != nil {
		t.Fatal(err)
	}
	windows, err := st.WindowsFor(ctx, org, vantage.MuteTarget(), time.Now())
	if err != nil || len(windows) != 1 || windows[0].WindowID != groupWindow {
		t.Fatalf("windows of the vantage alert = %+v, %v; want the agent's group window", windows, err)
	}
	if windows, err = st.WindowsFor(ctx, org, combined.MuteTarget(), time.Now()); err != nil || len(windows) != 0 {
		t.Fatalf("windows of the combined alert = %+v, %v; want none", windows, err)
	}
}
