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
			group := uuid.Must(uuid.NewV7())
			if _, err := env.d.Pool().Exec(context.Background(),
				`INSERT INTO monitoring_groups (id, org_id, name, selector, priority) VALUES ($1, $2, 'db', 'role=db', 0)`, group, env.org); err != nil {
				t.Fatal(err)
			}
			now := env.clock.Now()
			if _, err := env.d.Pool().Exec(context.Background(), `INSERT INTO maintenance_windows
				(id, org_id, name, target_kind, monitoring_group_id, starts_at, ends_at, reason)
				VALUES ($1, $2, 'db silence', 'monitoring_group', $3, $4, $5, 'silence')`,
				uuid.Must(uuid.NewV7()), env.org, group, now.Add(-time.Hour), now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			var groups memberOf
			if tc.inGroup {
				groups = memberOf{group}
			}
			env.follower = alertroutes.NewFollower(env.d, env.store, groups, env.rotations, env.enq,
				"https://pulsix.example", env.clock.Now, slog.New(slog.NewTextHandler(env.log, nil)))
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
