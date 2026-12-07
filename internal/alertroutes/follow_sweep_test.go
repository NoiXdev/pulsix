package alertroutes_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/rules"
)

// TestTickSurvivesADatabaseFailureAtEveryStep fails each statement of a
// follower's life in turn (testdb.QueryFailer.Sweep): a tick that delivers
// an opened alert through a plain route and the first rung of an
// escalation route, then the tick five minutes later that fires the
// second rung. Each run is a fresh organization. A failed statement fails
// its tick with the cause, or is one the tick logs and passes over; the
// ticks after a failure decide what the failed one left undecided, so the
// second rung is still reached and recorded.
func TestTickSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	var env *followEnv
	var alert uuid.UUID
	steps := failer.Sweep(t, func() func() error {
		env = newFollowEnvOn(t, d)
		env.route(alertroutes.ScopeOrg, nil, []rules.State{rules.StateCrit}, []alerts.EventKind{alerts.EventOpened}, []uuid.UUID{env.channel})
		env.routeWithSteps([]alertroutes.Step{
			{Position: 1, Delay: 5 * time.Minute, ChannelIDs: []uuid.UUID{env.channel}},
			{Position: 2, Delay: 5 * time.Minute, ChannelIDs: []uuid.UUID{env.channel}},
		})
		alert = env.openCritAlert()
		return func() error {
			if err := env.follower.Tick(context.Background(), env.org); err != nil {
				return err
			}
			env.clock.advance(5 * time.Minute)
			if err := env.follower.Tick(context.Background(), env.org); err != nil {
				return err
			}
			env.clock.advance(5 * time.Minute)
			return env.follower.Tick(context.Background(), env.org)
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed: %v does not carry the failure", step, err)
		}
		// The next ticks pick up what the failed one left.
		for range 3 {
			if err := env.follower.Tick(context.Background(), env.org); err != nil {
				t.Fatalf("step %d failed: the tick after it = %v", step, err)
			}
			env.clock.advance(5 * time.Minute)
		}
		// The fixture's enqueuer is not transactional, so a rolled-back
		// tick's message stays counted there; the alert's own record of
		// the rung is what committed.
		if _, ok := env.escalatedEvent(alert, 2); !ok {
			t.Errorf("step %d failed (%.80s): rung 2 never recorded after the recovery ticks", step, failer.FailedSQL())
		}
	})
	if steps < 20 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
