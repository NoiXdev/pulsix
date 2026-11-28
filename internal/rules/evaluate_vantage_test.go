package rules_test

import (
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// The vantage tuples the 3.77 cases judge: the web check's response time,
// combined and from two vantage points, and the manager's status code.
var (
	webAgent         = uuid.MustParse("44444444-4444-4444-8444-444444444444").String()
	webT             = rules.Tuple{CheckKey: "web", Metric: "http.response_ms"}
	webManagerT      = rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: "manager"}
	webAgentT        = rules.Tuple{CheckKey: "web", Metric: "http.response_ms", Vantage: webAgent}
	webManagerCodeT  = rules.Tuple{CheckKey: "web", Metric: "http.status_code", Vantage: "manager"}
	slowFromVantage  = uuid.MustParse("55555555-5555-4555-8555-555555555555")
	slowFromAnywhere = func() rules.Rule {
		r := evalRule(slowFromVantage, webManagerT, rules.SeverityCrit, compare(">", metric("http.response_ms"), number(500)))
		r.CheckKey, r.PerVantage = "http", true
		return r
	}
)

// TestEvaluateJudgesEachVantageOnItsOwnValues (backlog 3.77): two vantage
// points of one item read their own values, never each other's — the
// manager slow, the agent fast — and the combined tuple stays ok.
func TestEvaluateJudgesEachVantageOnItsOwnValues(t *testing.T) {
	r := slowFromAnywhere()
	res := rules.Evaluate(rules.Snapshot{
		Now: at(10),
		Tuples: []rules.TupleSnapshot{
			snap(webT, 120, at(10), oneMin),
			snap(webManagerT, 900, at(10), oneMin),
			snap(webAgentT, 80, at(10), oneMin),
		},
		Effective: []rules.Effective{eff(r, webManagerT), eff(r, webAgentT)},
	})
	got := map[rules.Tuple]rules.State{}
	for _, st := range res.States {
		got[st.Tuple] = st.State
	}
	want := map[rules.Tuple]rules.State{webT: rules.StateOK, webManagerT: rules.StateCrit, webAgentT: rules.StateOK}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
}

// TestEvaluateVantageStatesStayOutOfTheRollUp (R7): a crit vantage and an
// unknown one (a probe error) leave the host's roll-up at what the
// combined tuples say, and its counts with it.
func TestEvaluateVantageStatesStayOutOfTheRollUp(t *testing.T) {
	r := slowFromAnywhere()
	broken := snap(webAgentT, 0, at(10), oneMin)
	broken.Value, broken.Err = nil, "connection refused"
	res := rules.Evaluate(rules.Snapshot{
		Now:       at(10),
		Tuples:    []rules.TupleSnapshot{snap(webT, 120, at(10), oneMin), snap(webManagerT, 900, at(10), oneMin), broken},
		Effective: []rules.Effective{eff(r, webManagerT), eff(r, webAgentT)},
	})
	if len(res.States) != 3 {
		t.Fatalf("states = %+v, want three", res.States)
	}
	if res.Host.State != rules.StateOK || res.Host.Crit != 0 || res.Host.Unknown != 0 {
		t.Fatalf("roll-up = %+v, want ok with no crit or unknown counted", res.Host)
	}
}

// TestEvaluateDropsVanishedVantageStates (R8): a stored vantage state whose
// tuple is no longer loaded (the vantage was pruned, or no per-vantage rule
// reaches it) is dropped, so its row goes and the sweep closes its alert;
// a combined tuple that is not loaded keeps its row, as before.
func TestEvaluateDropsVanishedVantageStates(t *testing.T) {
	res := rules.Evaluate(rules.Snapshot{
		Now:    at(10),
		Tuples: []rules.TupleSnapshot{snap(webT, 120, at(10), oneMin), snap(webManagerT, 100, at(10), oneMin)},
		Previous: prev(
			was(webT, rules.StateOK, at(0)), was(webManagerT, rules.StateOK, at(0)),
			was(webAgentT, rules.StateCrit, at(0)), was(webManagerCodeT, rules.StateOK, at(0)),
			was(cpuT, rules.StateWarn, at(0)),
		),
	})
	want := []rules.Tuple{webAgentT, webManagerCodeT}
	if !reflect.DeepEqual(res.Dropped, want) {
		t.Fatalf("dropped = %+v, want %+v", res.Dropped, want)
	}
}

// TestWindowRequestsCarryTheVantage (backlog 3.140, R1): a per-vantage
// rule's window is requested once per vantage it judges, each request
// naming its vantage, and a combined rule's identical window stays a
// separate request on the combined series.
func TestWindowRequestsCarryTheVantage(t *testing.T) {
	r := slowFromAnywhere()
	r.Trigger = compare(">", window("http.response_ms", "avg", 300), number(500))
	combined := evalRule(uuid.MustParse("66666666-6666-4666-8666-666666666666"), webT, rules.SeverityCrit, r.Trigger)
	combined.CheckKey = "http"
	got := rules.WindowRequests(rules.Snapshot{
		Now: at(10),
		Tuples: []rules.TupleSnapshot{
			snap(webT, 120, at(10), oneMin), snap(webManagerT, 900, at(10), oneMin), snap(webAgentT, 80, at(10), oneMin),
		},
		Effective: []rules.Effective{eff(combined, webT), eff(r, webManagerT), eff(r, webAgentT)},
	})
	item := rules.ItemKey{CheckKey: "web"}
	want := []rules.WindowRequest{
		{Key: item, Metric: "http.response_ms", Agg: "avg", Seconds: 300},
		{Key: item, Metric: "http.response_ms", Agg: "avg", Seconds: 300, Vantage: "manager"},
		{Key: item, Metric: "http.response_ms", Agg: "avg", Seconds: 300, Vantage: webAgent},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("window requests = %+v, want %+v", got, want)
	}
}

// TestEvaluateJudgesEachVantageOnItsOwnWindow (R1, R4): each vantage reads
// its own window — the manager's slow average fires — and a vantage whose
// window held no sample does not match, though the combined series' same
// window would.
func TestEvaluateJudgesEachVantageOnItsOwnWindow(t *testing.T) {
	r := slowFromAnywhere()
	r.Trigger = compare(">", window("http.response_ms", "avg", 300), number(500))
	item := rules.ItemKey{CheckKey: "web"}
	res := rules.Evaluate(rules.Snapshot{
		Now:       at(10),
		Tuples:    []rules.TupleSnapshot{snap(webManagerT, 100, at(10), oneMin), snap(webAgentT, 100, at(10), oneMin)},
		Effective: []rules.Effective{eff(r, webManagerT), eff(r, webAgentT)},
		Windows: map[rules.WindowRequest]float64{
			{Key: item, Metric: "http.response_ms", Agg: "avg", Seconds: 300, Vantage: "manager"}: 900,
			{Key: item, Metric: "http.response_ms", Agg: "avg", Seconds: 300}:                     900,
		},
	})
	got := map[rules.Tuple]rules.State{}
	for _, st := range res.States {
		got[st.Tuple] = st.State
	}
	want := map[rules.Tuple]rules.State{webManagerT: rules.StateCrit, webAgentT: rules.StateOK}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
}
