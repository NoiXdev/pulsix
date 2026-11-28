package alerts_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/rules"
)

// vantageSubject is tupleSubject seen from one vantage point (backlog
// 3.77).
func vantageSubject(vantage string) alerts.Subject {
	s := tupleSubject("web", "", "http.response_ms")
	s.Vantage = vantage
	return s
}

func vantageStateAt(sub alerts.Subject, state rules.State) rules.TupleState {
	st := stateAt(sub, state, t0)
	st.Tuple.Vantage = sub.Vantage
	return st
}

// TestReconcileOpensOneAlertPerVantage (backlog 3.77): two vantage points
// of one tuple at warn open two alerts, each naming its vantage, beside
// the combined tuple's own; one already open is advanced, not duplicated;
// a vantage reading ok closes only its own.
func TestReconcileOpensOneAlertPerVantage(t *testing.T) {
	agent := uuid.MustParse("33333333-3333-4333-8333-333333333333").String()
	combined, manager, fromAgent := vantageSubject(""), vantageSubject("manager"), vantageSubject(agent)
	openManager := alerts.Alert{ID: uuid.Must(uuid.NewV7()), Subject: manager, Severity: rules.StateWarn, OpenedAt: t0}
	openAgent := alerts.Alert{ID: uuid.Must(uuid.NewV7()), Subject: fromAgent, Severity: rules.StateWarn, OpenedAt: t0}

	got := alerts.Reconcile(input(
		vantageStateAt(combined, rules.StateWarn),
		vantageStateAt(manager, rules.StateWarn),
		vantageStateAt(fromAgent, rules.StateOK),
	), []alerts.Alert{openManager, openAgent}, nil)

	if len(got) != 2 {
		t.Fatalf("actions = %+v, want an opening and a close", got)
	}
	if got[0].Kind != alerts.ActionOpen || got[0].Subject != combined {
		t.Errorf("first action = %+v, want the combined tuple opened", got[0])
	}
	if got[1].Kind != alerts.ActionClose || got[1].AlertID != openAgent.ID {
		t.Errorf("second action = %+v, want the agent's alert closed", got[1])
	}

	opened := alerts.Reconcile(input(vantageStateAt(manager, rules.StateCrit), vantageStateAt(fromAgent, rules.StateWarn)), nil, nil)
	if len(opened) != 2 || opened[0].Subject != manager || opened[1].Subject != fromAgent {
		t.Fatalf("actions = %+v, want one opening per vantage", opened)
	}
}
