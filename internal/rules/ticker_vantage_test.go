package rules_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// TestTickHoldsWindowedVantagesWhenTheirReadFails (backlog 3.140 fix round
// 1, finding 1): the per-vantage windows are read in a statement of their
// own, and when that read fails the host is still evaluated — the combined
// tuple on its combined window, a vantage tuple without a window on its
// value — while the vantage tuple whose rule needs the failed window is
// held: its stored crit stands, unwritten and out of the roll-up, so its
// alert neither closes nor moves, and its state is not dropped.
func TestTickHoldsWindowedVantagesWhenTheirReadFails(t *testing.T) {
	item := rules.ItemKey{CheckKey: "web"}
	avg5 := window("http.response_ms", "avg", 300)
	combinedRule := evalRule(uuid.MustParse("71111111-1111-4111-8111-111111111111"), webT, rules.SeverityCrit, compare(">", avg5, number(500)))
	combinedRule.CheckKey = "http"
	vantageRule := slowFromAnywhere()
	vantageRule.Trigger = compare(">", avg5, number(500))
	codeRule := evalRule(uuid.MustParse("72222222-2222-4222-8222-222222222222"), webManagerCodeT, rules.SeverityCrit,
		compare(">=", metric("http.status_code"), number(500)))
	codeRule.CheckKey, codeRule.PerVantage = "http", true

	stood := was(webManagerT, rules.StateCrit, tickEpoch.Add(-time.Hour))
	stood.RuleID = &vantageRule.ID
	store := newFakeEvalStore(rules.HostLoad{
		Tuples: []rules.TupleSnapshot{
			snap(webT, 100, tickEpoch, time.Minute),
			snap(webManagerT, 100, tickEpoch, time.Minute),
			snap(webManagerCodeT, 200, tickEpoch, time.Minute),
		},
		Effective: []rules.Effective{eff(combinedRule, webT), eff(vantageRule, webManagerT), eff(codeRule, webManagerCodeT)},
		Previous:  prev(was(webT, rules.StateOK, tickEpoch.Add(-time.Hour)), stood),
		Changes30: map[rules.Tuple]int{},
	}, due(hostA))
	store.windows = map[rules.WindowRequest]float64{{Key: item, Metric: "http.response_ms", Agg: "avg", Seconds: 300}: 900}
	store.vantageWindowErr = errors.New("canceling statement due to statement timeout")
	log, buf := quietLogger()

	tk := rules.NewTicker(store, &fakeSink{}, rules.WithTickerClock(func() time.Time { return tickEpoch }), rules.WithTickerLogger(log))
	if n, err := tk.Tick(context.Background()); err != nil || n != 1 {
		t.Fatalf("Tick = %d, %v; want the host evaluated", n, err)
	}
	res, ok := store.appliedFor(hostA)
	if !ok {
		t.Fatal("the host was not applied")
	}
	got := map[rules.Tuple]rules.State{}
	for _, st := range res.States {
		got[st.Tuple] = st.State
	}
	if len(got) != 2 || got[webT] != rules.StateCrit || got[webManagerCodeT] != rules.StateOK {
		t.Fatalf("states = %v, want the combined tuple crit on its window and the status code ok; the windowed vantage held", got)
	}
	if res.Host.State != rules.StateCrit || res.Host.Crit != 1 {
		t.Fatalf("roll-up = %+v, want the combined crit alone: a held vantage state stays out of it", res.Host)
	}
	if len(res.Dropped) != 0 || len(res.Unmeasured) != 0 {
		t.Fatalf("dropped %v, unmeasured %v; want the held vantage state kept", res.Dropped, res.Unmeasured)
	}
	if reqs := store.reqs[hostA]; len(reqs) != 2 || reqs[0].Vantage != "" || reqs[1].Vantage != "manager" {
		t.Fatalf("window requests = %+v, want the combined one, then the vantage one in a call of its own", reqs)
	}
	if !strings.Contains(buf.String(), "per-vantage window") {
		t.Fatalf("log = %q, want the failed per-vantage read named", buf.String())
	}
}
