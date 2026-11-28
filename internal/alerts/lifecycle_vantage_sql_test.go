package alerts_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// seedProbeAgent adds a second host to host's organization and zone, the
// agent whose vantage point a per-vantage alert names.
func seedProbeAgent(t *testing.T, d *db.DB, org, host uuid.UUID, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(context.Background(), `
		INSERT INTO hosts (id, org_id, zone_id, name, facts)
		SELECT $1, org_id, zone_id, $3, '{}' FROM hosts WHERE org_id = $2 AND id = $4`,
		id, org, name, host); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestPerVantageRuleOpensAlertNamingTheVantage (backlog 3.77, R5, R9): an
// evaluation with two vantage points at warn and crit opens one alert per
// vantage beside nothing for the combined tuple, each naming its vantage
// and, for an agent, its host's current name; the alert's timeline reads
// its own vantage's state changes. Once a vantage's state row is gone (the
// evaluator dropped it, R8) the sweep closes its alert stale and leaves
// the other open.
func TestPerVantageRuleOpensAlertNamingTheVantage(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d)
	agent := seedProbeAgent(t, d, org, host, "probe-fra")
	st := alerts.NewSQLStore(d)
	svc := alerts.NewService(st, time.Now)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond)

	manager := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	fromAgent := rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: agent.String()}
	for _, tu := range []rules.Tuple{manager, fromAgent} {
		if _, err := d.Pool().Exec(ctx, `INSERT INTO check_states (org_id, host_id, check_key, metric, vantage, state, since, evaluated_at)
			VALUES ($1, $2, $3, $4, $5, 'warn', $6, $6)`, org, host, tu.CheckKey, tu.Metric, tu.Vantage, at); err != nil {
			t.Fatal(err)
		}
	}
	tx := beginTx(t, d)
	if err := svc.Apply(ctx, tx, rules.AlertInput{
		OrgID: org, HostID: host, At: at,
		States: []rules.TupleState{
			{Tuple: rules.Tuple{CheckKey: "web", Metric: "http.response_ms"}, State: rules.StateOK, Since: at, EvaluatedAt: at},
			{Tuple: manager, State: rules.StateWarn, Since: at, EvaluatedAt: at},
			{Tuple: fromAgent, State: rules.StateCrit, Since: at, EvaluatedAt: at},
		},
		Host: rules.HostState{HostID: host, State: rules.StateOK, Since: at, EvaluatedAt: at},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	views, _, err := svc.List(ctx, org, alerts.Filter{}, "", 10)
	if err != nil || len(views) != 2 {
		t.Fatalf("List = %d alerts, %v; want one per vantage", len(views), err)
	}
	byVantage := map[string]alerts.View{}
	for _, v := range views {
		byVantage[v.Subject.Vantage] = v
	}
	if v := byVantage["manager"]; v.Severity != rules.StateWarn || v.VantageName != "" {
		t.Errorf("manager alert = %+v, want warn and no host name", v)
	}
	agentAlert := byVantage[agent.String()]
	if agentAlert.Severity != rules.StateCrit || agentAlert.VantageName != "probe-fra" {
		t.Errorf("agent alert = %+v, want crit named probe-fra", agentAlert)
	}
	if got, err := svc.Get(ctx, org, agentAlert.ID); err != nil || got.VantageName != "probe-fra" || got.Subject.Vantage != agent.String() {
		t.Errorf("Get = %+v, %v; want the agent's vantage and name", got.View, err)
	}

	if _, err := d.Pool().Exec(ctx, `DELETE FROM check_states WHERE host_id = $1 AND vantage = $2`, host, agent.String()); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(ctx, at.Add(time.Minute)); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	views, _, err = svc.List(ctx, org, alerts.Filter{}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		switch v.Subject.Vantage {
		case agent.String():
			if v.ClosedAt == nil || v.ClosedReason != alerts.Stale {
				t.Errorf("vanished vantage's alert = %+v, want closed stale", v.Alert)
			}
		case "manager":
			if v.ClosedAt != nil {
				t.Errorf("manager's alert closed: %+v", v.Alert)
			}
		}
	}
}

// TestVantageAlertsAdoptOnlyTheirOwnEpisode (backlog 3.77 R8, fix round 1,
// finding 5): the combined tuple and two vantage points were acknowledged
// and closed stale; reopening within the hour, each vantage takes over its
// own episode's acknowledgement, and a third vantage — whose tuple has no
// episode of its own — adopts nothing, not even the combined one's.
func TestVantageAlertsAdoptOnlyTheirOwnEpisode(t *testing.T) {
	d := testdb.Open(t)
	org, host := seedHost(t, d)
	agent := seedProbeAgent(t, d, org, host, "probe-fra").String()
	other := seedProbeAgent(t, d, org, host, "probe-ams").String()
	st := alerts.NewSQLStore(d)
	svc := alerts.NewService(st, time.Now)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond)

	tuple := func(v string) rules.Tuple {
		return rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: v}
	}
	subject := func(v string) alerts.Subject {
		return alerts.Subject{HostID: host, Scope: alerts.ScopeTuple, CheckKey: "web", Metric: "http.response_ms", Vantage: v}
	}
	notes := map[string]string{"": "combined known", "manager": "server known", agent: "fra known"}
	prev := map[string]uuid.UUID{}
	tx := beginTx(t, d)
	for v := range notes {
		if err := st.Execute(ctx, tx, org, []alerts.Action{
			{Kind: alerts.ActionOpen, Subject: subject(v), At: at.Add(-time.Hour), Severity: rules.StateWarn},
		}); err != nil {
			t.Fatal(err)
		}
	}
	open, err := st.OpenForHost(ctx, tx, org, host)
	if err != nil || len(open) != 3 {
		t.Fatalf("open = %d, %v", len(open), err)
	}
	for _, a := range open {
		prev[a.Subject.Vantage] = a.ID
		if _, err := tx.Exec(ctx, `UPDATE alerts SET acknowledged_at = $2, acknowledged_severity = 'warn', ack_note = $3 WHERE id = $1`,
			a.ID, at.Add(-50*time.Minute), notes[a.Subject.Vantage]); err != nil {
			t.Fatal(err)
		}
		if err := st.Execute(ctx, tx, org, []alerts.Action{{Kind: alerts.ActionClose, AlertID: a.ID, At: at.Add(-10 * time.Minute), Reason: alerts.Stale}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	tx = beginTx(t, d)
	state := func(v string) rules.TupleState {
		return rules.TupleState{Tuple: tuple(v), State: rules.StateWarn, Since: at, EvaluatedAt: at}
	}
	if err := svc.Apply(ctx, tx, rules.AlertInput{
		OrgID: org, HostID: host, At: at,
		States: []rules.TupleState{state("manager"), state(agent), state(other)},
		Host:   rules.HostState{HostID: host, State: rules.StateOK, Since: at, EvaluatedAt: at},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	reopened, err := st.OpenForHost(ctx, tx, org, host)
	if err != nil || len(reopened) != 3 {
		t.Fatalf("reopened = %d, %v", len(reopened), err)
	}
	for _, a := range reopened {
		switch v := a.Subject.Vantage; v {
		case "manager", agent:
			if a.ContinuesAlertID == nil || *a.ContinuesAlertID != prev[v] || a.AckNote != notes[v] {
				t.Errorf("vantage %s: continues %v note %q, want its own episode %s and %q", v, a.ContinuesAlertID, a.AckNote, prev[v], notes[v])
			}
		case other:
			if a.ContinuesAlertID != nil || a.AckSeverity != "" {
				t.Errorf("a vantage without an episode adopted %v (ack %q)", a.ContinuesAlertID, a.AckSeverity)
			}
		default:
			t.Errorf("unexpected open alert %+v", a.Subject)
		}
	}
}
