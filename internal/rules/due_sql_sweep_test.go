package rules_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestTickerSurvivesADatabaseFailureAtEveryStep fails each statement of
// one evaluation tick in turn (testdb.QueryFailer.Sweep): a dirty host
// whose window-and-fact rule turns critical is claimed, loaded, evaluated
// and written back. Each run is a fresh organization. A failed statement
// fails the tick with the cause, or is one the tick logs and postpones the
// host for, its transaction rolled back whole.
func TestTickerSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	store := rules.NewEvalSQLStore(d, cpuMinute(), items.NewSQLStore(d), testAgentWindow, discard())
	now := time.Now().UTC().Truncate(time.Microsecond)
	tk := rules.NewTicker(store, &fakeSink{}, rules.WithTickerClock(func() time.Time { return now }), rules.WithTickerLogger(discard()))
	cpu := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	n := 0
	var org, host uuid.UUID
	steps := failer.Sweep(t, func() func() error {
		n++
		org = seedOrg(t, d, "eval-sweep-"+strconv.Itoa(n))
		host = seedHost(t, d, org, "h")
		insertCurrent(t, d, org, host, cpu, ptr(95.0), nil, now.Add(-10*time.Second), "")
		insertSample(t, d, org, host, cpu, now.Add(-5*time.Minute), ptr(90.0), nil)
		insertCheckState(t, d, org, host, stateRow{tuple: cpu, state: rules.StateOK, since: now.Add(-time.Hour), evaluatedAt: now.Add(-time.Minute)})
		rule := hostRule(org, host)
		rule.Severity = rules.SeverityCrit
		rule.For = 0
		rule.Mode = "expression"
		rule.Trigger = compare(">", window("cpu.used_pct", "avg", 600), number(50))
		if err := rules.NewSQLStore(d).Create(context.Background(), rule); err != nil {
			t.Fatal(err)
		}
		markDirty(t, d, org, host)
		return func() error {
			_, err := tk.Tick(context.Background())
			return err
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
		// The host's transaction rolls back whole: its state is the
		// seeded ok, or crit when the failure came after the commit.
		states, err := rules.NewSQLStore(d).StatesForHost(context.Background(), org, host)
		if err != nil || len(states) != 1 || (states[0].State != rules.StateOK && states[0].State != rules.StateCrit) {
			t.Errorf("step %d failed (%.80s): the host's states = %+v, %v; want the one tuple, ok or crit", step, failer.FailedSQL(), states, err)
		}
	})
	if steps < 10 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
	if states, err := rules.NewSQLStore(d).StatesForHost(context.Background(), org, host); err != nil || len(states) != 1 || states[0].State != rules.StateCrit {
		t.Fatalf("the clean run left states %+v, %v; want one crit", states, err)
	}
}
