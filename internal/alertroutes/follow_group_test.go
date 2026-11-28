package alertroutes_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/rules"
)

// memberOf is a GroupReader that puts every host in the given groups.
type memberOf []uuid.UUID

func (m memberOf) GroupsForHost(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return m, nil
}

// monitoringGroup inserts a monitoring group of the fixture's organization.
func (e *followEnv) monitoringGroup() uuid.UUID {
	e.t.Helper()
	group := uuid.Must(uuid.NewV7())
	if _, err := e.d.Pool().Exec(context.Background(),
		`INSERT INTO monitoring_groups (id, org_id, name, selector, priority) VALUES ($1, $2, 'db', 'role=db', 0)`, group, e.org); err != nil {
		e.t.Fatal(err)
	}
	return group
}

// groupSilence puts a monitoring group under a silence over [start, end),
// created at the fixture clock's now, as windowWithReason does for a host.
func (e *followEnv) groupSilence(group uuid.UUID, start, end time.Time) {
	e.t.Helper()
	if _, err := e.d.Pool().Exec(context.Background(), `INSERT INTO maintenance_windows
		(id, org_id, name, target_kind, monitoring_group_id, starts_at, ends_at, reason, created_at, updated_at)
		VALUES ($1, $2, $3, 'monitoring_group', $4, $5, $6, 'silence', $7, $7)`,
		uuid.Must(uuid.NewV7()), e.org, "group silence "+uuid.NewString(), group, start, end, e.clock.Now()); err != nil {
		e.t.Fatal(err)
	}
}

// withGroups rebuilds the follower with groups as its membership.
func (e *followEnv) withGroups(groups alertroutes.GroupReader) {
	e.follower = alertroutes.NewFollower(e.d, e.store, groups, e.rotations, e.enq,
		"https://pulsix.example", e.clock.Now, slog.New(slog.NewTextHandler(e.log, nil)))
}

// TestAMonitoringGroupSilenceHoldsItsMembersAlerts (backlog 4.13): the
// follower's mute gate resolves a monitoring-group window through the same
// group membership its routing reads, so a silence on the group holds the
// alerts of a host in it and lets those of a host outside it through.
func TestAMonitoringGroupSilenceHoldsItsMembersAlerts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		inGroup  bool
		messages int
	}{{"member", true, 0}, {"not a member", false, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			env := newFollowEnv(t)
			group := env.monitoringGroup()
			now := env.clock.Now()
			env.groupSilence(group, now.Add(-time.Hour), now.Add(time.Hour))
			var groups memberOf
			if tc.inGroup {
				groups = memberOf{group}
			}
			env.withGroups(groups)
			env.route(alertroutes.ScopeOrg, nil, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{env.channel})
			env.openCritAlert()

			if err := env.follower.Tick(context.Background(), env.org); err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if len(env.enq.calls) != tc.messages {
				t.Fatalf("messages = %d, want %d", len(env.enq.calls), tc.messages)
			}
			if tc.inGroup {
				if got := env.ledgerState(); got != alertroutes.StateSuppressed {
					t.Fatalf("ledger state = %q, want %q", got, alertroutes.StateSuppressed)
				}
			}
		})
	}
}

// TestAMonitoringGroupSilenceHoldsTheChainThenResumesWithFullDelay (fix
// round 1, finding 6): the escalation gate and the escalation anchor read
// a monitoring-group window like a host's — rung 1 does not fire while
// the host's group is silenced, and waits out its full delay from the
// silence's end.
func TestAMonitoringGroupSilenceHoldsTheChainThenResumesWithFullDelay(t *testing.T) {
	env := newFollowEnv(t)
	group := env.monitoringGroup()
	env.withGroups(memberOf{group})
	env.openCritAlert()
	route := env.routeWithSteps([]alertroutes.Step{
		{Position: 1, Delay: 5 * time.Minute, ChannelIDs: []uuid.UUID{env.channel}},
	})
	if err := env.follower.Tick(context.Background(), env.org); err != nil { // base at t0
		t.Fatalf("Tick: %v", err)
	}

	env.clock.advance(time.Minute)
	env.groupSilence(group, env.clock.Now(), env.clock.Now().Add(10*time.Minute))

	env.clock.advance(5 * time.Minute)
	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick while silenced: %v", err)
	}
	if n := env.deliveriesTo(route, 1); n != 0 {
		t.Fatalf("rung 1 fired %d time(s) while the host's group was silenced, want 0", n)
	}

	env.clock.advance(6 * time.Minute) // one minute after the silence ended
	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n := env.deliveriesTo(route, 1); n != 0 {
		t.Fatalf("rung 1 fired %d time(s) the instant the silence lifted; it should wait out its delay", n)
	}

	env.clock.advance(4 * time.Minute) // five minutes after the silence ended
	if err := env.follower.Tick(context.Background(), env.org); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n := env.deliveriesTo(route, 1); n != 1 {
		t.Fatalf("rung 1 fired %d time(s) once the chain resumed, want 1", n)
	}
}
