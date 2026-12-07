package rules_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestApplyNamesTheFailingWrite: each write of applying one evaluation
// fails in turn (testdb.QueryFailer); Apply answers behind that write's
// wrap text inside the claim, and no state of that evaluation lands.
func TestApplyNamesTheFailingWrite(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org := seedOrg(t, d, "apply-steps")
	store := rules.NewEvalSQLStore(d, cpuMinute(), items.NewSQLStore(d), testAgentWindow, discard())
	now := time.Now().UTC().Truncate(time.Microsecond)
	cpu := rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}
	gone := rules.Tuple{CheckKey: "old", Metric: "old.metric"}
	res := rules.Result{
		Dropped: []rules.Tuple{gone},
		States:  []rules.TupleState{{Tuple: cpu, State: rules.StateCrit, Since: now, LastValue: ptr(95.0), EvaluatedAt: now}},
		Changes: []rules.Change{{At: now, Tuple: cpu, From: rules.StateOK, To: rules.StateCrit, Value: ptr(95.0)}},
		Host:    rules.HostState{State: rules.StateCrit, Crit: 1, Since: now, EvaluatedAt: now},
		NextDue: now.Add(90 * time.Second),
	}
	for _, c := range []struct{ query, want string }{
		{"DeleteCheckState", "delete dropped check state: "},
		{"UpsertCheckState", "upsert check state: "},
		{"InsertCheckStateChange", "insert state change: "},
		{"UpsertCheckHostState", "upsert host roll-up: "},
		{"AdvanceEvalCursor", "advance evaluation cursor: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			host := seedHost(t, d, org, "h-"+c.query)
			markDirty(t, d, org, host)
			failer.Fail(c.query, 1)
			defer failer.Reset()
			var applyErr error
			if _, err := store.ProcessDue(context.Background(), now, 10, func(ctx context.Context, due rules.Due) error {
				err := store.Apply(ctx, due, res)
				if due.HostID == host {
					applyErr = err
				}
				return err
			}); err != nil {
				t.Fatalf("ProcessDue: %v", err)
			}
			if !errors.Is(applyErr, context.Canceled) || !strings.HasPrefix(applyErr.Error(), c.want) {
				t.Fatalf("Apply = %v, want context.Canceled behind %q", applyErr, c.want)
			}
			states, err := rules.NewSQLStore(d).StatesForHost(context.Background(), org, host)
			if err != nil || len(states) != 0 {
				t.Fatalf("states after the failed apply = %+v, %v; want none", states, err)
			}
		})
	}

	// A zero roll-up deletes the host's row; that delete failing is named.
	host := seedHost(t, d, org, "h-zero")
	markDirty(t, d, org, host)
	failer.Fail("DeleteCheckHostState", 1)
	defer failer.Reset()
	var applyErr error
	if _, err := store.ProcessDue(context.Background(), now, 10, func(ctx context.Context, due rules.Due) error {
		err := store.Apply(ctx, due, rules.Result{NextDue: now.Add(time.Minute)})
		if due.HostID == host {
			applyErr = err
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(applyErr, context.Canceled) || !strings.HasPrefix(applyErr.Error(), "delete host roll-up: ") {
		t.Fatalf("Apply(zero roll-up) = %v", applyErr)
	}
}
