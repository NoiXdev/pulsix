package probes_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/probes"
)

// TestSQLStoreNamesEveryFailingStatement: each probe store statement fails
// in turn (testdb.QueryFailer) and the call answers behind its wrap text;
// an assignment of another organization is refused before any write, and
// a slot query without keys reads nothing.
func TestSQLStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	store := probes.NewSQLStore(d)
	org, host := seedStoreOrg(t, d, "probe-steps")
	agent, target := host("agent"), host("target")
	ctx := context.Background()
	scoped := db.WithOrgScope(ctx, org)
	now := time.Now().UTC().Truncate(time.Second)
	want := []probes.Assignment{asg(org, agent, target, "k", time.Minute, map[string]any{"port": float64(80)})}
	if err := store.ReplaceOrgAssignments(scoped, org, want); err != nil {
		t.Fatal(err)
	}
	changed := []probes.Assignment{asg(org, agent, target, "k", time.Minute, map[string]any{"port": float64(443)})}
	v := 1.5
	obs := []checks.Observation{{HostID: target, CheckKey: "k", Metric: "rtt_ms", At: now, Value: &v}}

	for _, c := range []struct {
		name, query, want string
		call              func() error
	}{
		{"replace", "ListProbeAssignmentsForOrg", "list probe assignments: ", func() error { return store.ReplaceOrgAssignments(scoped, org, changed) }},
		{"replace", "UpdateProbeAssignment", "write probe assignment ", func() error { return store.ReplaceOrgAssignments(scoped, org, changed) }},
		{"replace", "DeleteProbeAssignment", "delete probe assignment ", func() error { return store.ReplaceOrgAssignments(scoped, org, nil) }},
		{"agent", "ListProbeAssignmentsForAgent", "list agent probe assignments: ", func() error {
			_, err := store.AgentAssignments(scoped, org, agent)
			return err
		}},
		{"slots", "ListHostProbeSlotAgents", "list slot agents: ", func() error {
			_, err := store.HostSlotAgents(scoped, org, target, []string{"k"})
			return err
		}},
		{"record", "UpsertProbeCurrent", "upsert probe current: ", func() error { return store.RecordVantage(scoped, org, agent.String(), obs) }},
		{"record", "InsertProbeSample", "insert probe sample: ", func() error { return store.RecordVantage(scoped, org, agent.String(), obs) }},
		{"current", "ListProbeCurrent", "list probe current: ", func() error { _, err := store.VantageCurrent(scoped, org, target, "k"); return err }},
		{"host current", "ListHostProbeCurrent", "list probe current: ", func() error {
			_, err := store.HostVantageCurrent(scoped, org, target, []string{"k"})
			return err
		}},
		{"delete", "DeleteProbeCurrentExcept", "delete probe vantages: ", func() error { return store.DeleteVantages(scoped, org, target, "k", nil) }},
		{"series", "ProbeSeriesForHost", "vantage series: ", func() error {
			_, err := store.VantageSeries(scoped, org, target, "k", agent.String(), "", "rtt_ms", now.Add(-time.Hour), now, 10)
			return err
		}},
	} {
		t.Run(c.name+"/"+c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	got, err := store.AgentAssignments(scoped, org, agent)
	if err != nil || len(got) != 1 || got[0].Params["port"] != float64(80) {
		t.Fatalf("assignments after the failures = %+v, %v; want the first one", got, err)
	}
	foreign := asg(uuid.Must(uuid.NewV7()), agent, target, "k", time.Minute, nil)
	if err := store.ReplaceOrgAssignments(scoped, org, []probes.Assignment{foreign}); err == nil || !strings.Contains(err.Error(), "names organization") {
		t.Fatalf("foreign assignment = %v", err)
	}
	if slots, err := store.HostSlotAgents(scoped, org, target, nil); err != nil || len(slots) != 0 {
		t.Fatalf("slots of no keys = %v, %v", slots, err)
	}
	if err := store.RecordVantage(scoped, org, agent.String(), nil); err != nil {
		t.Fatalf("recording nothing = %v", err)
	}
}
