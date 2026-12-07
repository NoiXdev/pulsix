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

// TestLoadNamesTheFailingRead: each of a host load's own reads fails in
// turn (testdb.QueryFailer) and the load answers behind that read's wrap
// text instead of evaluating on part of its inputs. Facts that are not an
// object fail the load, named; no facts at all read as none.
func TestLoadNamesTheFailingRead(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org := seedOrg(t, d, "load-steps")
	host := seedHost(t, d, org, "h")
	now := time.Now().UTC().Truncate(time.Microsecond)
	insertCurrent(t, d, org, host, rules.Tuple{CheckKey: "cpu", Metric: "cpu.used_pct"}, ptr(95.0), nil, now.Add(-30*time.Second), "")
	store := rules.NewEvalSQLStore(d, cpuMinute(), items.NewSQLStore(d), testAgentWindow, discard())
	due := rules.Due{OrgID: org, HostID: host}
	load := func() error { _, err := store.Load(context.Background(), due, time.Now()); return err }

	for _, c := range []struct{ query, want string }{
		{"ListCheckCurrent", "list current values: "},
		{"GetHostPresence", "get host presence: "},
		{"ListRules", "list rules: "},
		{"GetHostFacts", "get host facts: "},
		{"ListCheckStates", "list check states: "},
		{"CountStateChangesInFlappingWindow", "count state changes: "},
		{"GetCheckHostState", "get host roll-up: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			if err := load(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	if _, err := d.Pool().Exec(context.Background(), `UPDATE hosts SET facts = '"not an object"'::jsonb WHERE id = $1`, host); err != nil {
		t.Fatal(err)
	}
	if err := load(); err == nil || !strings.HasPrefix(err.Error(), "decode host facts: ") {
		t.Fatalf("facts that are not an object: %v", err)
	}
	if _, err := d.Pool().Exec(context.Background(), `UPDATE hosts SET facts = '{}'::jsonb WHERE id = $1`, host); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(context.Background(), due, time.Now())
	if err != nil || len(got.Facts) != 0 {
		t.Fatalf("empty facts = %+v, %v", got.Facts, err)
	}
}
