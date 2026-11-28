// A resolve or an acknowledgement owed to a route whose escalation step
// woke somebody crosses the route's shut delivery window (backlog 2.147,
// owner decision 2026-11-28): the step fired through the shut window, so
// the people it and the route reached hear the end of it at once. A route
// with no step that reached anybody keeps holding them.
package alertroutes_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/rules"
)

// afterHours is Monday 2026-01-05 at hh:mm UTC; businessHours() is open
// from 09:00 to 18:00.
func afterHours(hh, mm int) time.Time {
	return time.Date(2026, 1, 5, hh, mm, 0, 0, time.UTC)
}

// businessHoursLadder creates the row's route: severities as given,
// business hours, no breakthrough severity, the fixture's channel, and one
// step delay after the page to step.
func (e *followEnv) businessHoursLadder(severities []rules.State, delay time.Duration, step uuid.UUID) uuid.UUID {
	e.t.Helper()
	return e.createRoute(alertroutes.Input{
		Enabled: true, Scope: alertroutes.ScopeOrg, Severities: severities,
		Events: []alerts.EventKind{alerts.EventOpened, alerts.EventAcknowledged, alerts.EventAckVoided,
			alerts.EventClosed},
		Channels: []uuid.UUID{e.channel},
		Window:   businessHours(),
		Steps:    []alertroutes.Step{{Position: 1, Delay: delay, ChannelIDs: []uuid.UUID{step}}},
	})
}

// pageAt1755 opens a crit alert at 17:55, inside the window, and ticks:
// the route pages its own channel.
func (e *followEnv) pageAt1755() uuid.UUID {
	e.t.Helper()
	e.clock.set(afterHours(17, 55))
	alert := e.openCritAlert()
	e.tickOnce()
	if got := e.itemsTo(e.channel, alert, alerts.EventOpened); got != 1 {
		e.t.Fatalf("opened items to the route's channel at 17:55 = %d, want 1", got)
	}
	return alert
}

// riseVoidingAck raises alert to severity through the real write path as
// Reconcile does for a rise that outran the acknowledgement: the severity
// moves and an ack_voided event is written (setSeverity's own path with
// VoidsAck set).
func (e *followEnv) riseVoidingAck(alert uuid.UUID, severity rules.State) {
	e.t.Helper()
	ctx := context.Background()
	tx, err := e.d.Begin(ctx)
	if err != nil {
		e.t.Fatalf("begin rise: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := e.alertStore.Execute(ctx, tx, e.org, []alerts.Action{
		{Kind: alerts.ActionSeverity, AlertID: alert, At: e.clock.Now(), Severity: severity, VoidsAck: true},
	}); err != nil {
		e.t.Fatalf("rise voiding the acknowledgement: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		e.t.Fatalf("commit rise: %v", err)
	}
}

// TestAResolveAfterAStepFiredBreaksThroughTheWindow is the row's own
// scenario: a business-hours route without crit breakthrough pages at
// 17:55, step 1 fires at 18:10 after the window shut, the alert resolves
// at 18:30. The resolve goes out at 18:30 to the step's channel and the
// route's own; before 2.147 it was held and then retired unsent.
func TestAResolveAfterAStepFiredBreaksThroughTheWindow(t *testing.T) {
	env := newFollowEnv(t)
	step := env.secondChannel()
	route := env.businessHoursLadder([]rules.State{rules.StateCrit}, 15*time.Minute, step)
	alert := env.pageAt1755()

	env.clock.set(afterHours(18, 10))
	env.tickOnce()
	if n := env.deliveriesTo(route, 1); n != 1 {
		t.Fatalf("step 1 fired %d time(s) at 18:10, want 1", n)
	}

	env.clock.set(afterHours(18, 30))
	env.closeAlert(alert)
	before := env.enq.count()
	env.tickOnce()

	for _, c := range []struct {
		name    string
		channel uuid.UUID
	}{{"the route's own channel", env.channel}, {"step 1's channel", step}} {
		if got := env.itemsTo(c.channel, alert, alerts.EventClosed); got != 1 {
			t.Errorf("closed items to %s = %d, want 1", c.name, got)
		}
	}
	if got := env.closedLedger(alert); got != alertroutes.StateSent {
		t.Errorf("closed event ledger = %q, want %q", got, alertroutes.StateSent)
	}
	env.enq.mu.Lock()
	defer env.enq.mu.Unlock()
	for _, ev := range env.enq.events[before:] {
		if !ev.At.Equal(afterHours(18, 30)) {
			t.Errorf("resolve message enqueued at %s, want 18:30", ev.At)
		}
	}
}

// TestAResolveWithoutAFiredStepStaysHeld keeps today's behaviour for a
// route whose ladder never climbed: the 18:30 resolve is held, and once
// the alert has closed the next tick retires it unsent.
func TestAResolveWithoutAFiredStepStaysHeld(t *testing.T) {
	env := newFollowEnv(t)
	step := env.secondChannel()
	env.businessHoursLadder([]rules.State{rules.StateCrit}, time.Hour, step)
	alert := env.pageAt1755()

	env.clock.set(afterHours(18, 30))
	env.closeAlert(alert)
	env.tickOnce()
	if got := env.closedLedger(alert); got != alertroutes.StateDeferred {
		t.Errorf("closed event ledger = %q, want %q", got, alertroutes.StateDeferred)
	}
	env.clock.advance(time.Minute)
	env.tickOnce()

	if got := env.closedItems(alert); got != 0 {
		t.Errorf("closed items = %d, want 0", got)
	}
	if got := env.closedLedger(alert); got != alertroutes.StateExpired {
		t.Errorf("closed event ledger after the next tick = %q, want %q", got, alertroutes.StateExpired)
	}
}

// TestAStepThatReachedNobodyDoesNotBreakThrough pins ruling R1: step 1's
// channel is deleted before it fires, so it fires at 18:10 and wakes
// nobody. The resolve is held as on a route whose ladder never climbed.
func TestAStepThatReachedNobodyDoesNotBreakThrough(t *testing.T) {
	env := newFollowEnv(t)
	step := env.secondChannel()
	route := env.businessHoursLadder([]rules.State{rules.StateCrit}, 15*time.Minute, step)
	alert := env.pageAt1755()
	env.deleteChannel(step)

	env.clock.set(afterHours(18, 10))
	env.tickOnce()
	if _, ok := env.ledgerRow(alert, route, 1); !ok {
		t.Fatal("step 1 did not fire at 18:10")
	}

	env.clock.set(afterHours(18, 30))
	env.closeAlert(alert)
	env.tickOnce()

	if got := env.closedItems(alert); got != 0 {
		t.Errorf("closed items = %d, want 0", got)
	}
	if got := env.closedLedger(alert); got != alertroutes.StateDeferred {
		t.Errorf("closed event ledger = %q, want %q", got, alertroutes.StateDeferred)
	}
}

// TestAnAcknowledgementAfterAStepFiredBreaksThrough: somebody takes the
// alert at 18:20, after step 1 woke a second person at 18:10. Both hear it
// at once instead of in the morning.
func TestAnAcknowledgementAfterAStepFiredBreaksThrough(t *testing.T) {
	env := newFollowEnv(t)
	step := env.secondChannel()
	env.businessHoursLadder([]rules.State{rules.StateCrit}, 15*time.Minute, step)
	alert := env.pageAt1755()
	env.clock.set(afterHours(18, 10))
	env.tickOnce()

	env.clock.set(afterHours(18, 20))
	env.acknowledge(alert)
	env.tickOnce()

	for _, c := range []struct {
		name    string
		channel uuid.UUID
	}{{"the route's own channel", env.channel}, {"step 1's channel", step}} {
		if got := env.itemsTo(c.channel, alert, alerts.EventAcknowledged); got != 1 {
			t.Errorf("acknowledged items to %s = %d, want 1", c.name, got)
		}
	}
	if got := env.eventLedger(alert, alerts.EventAcknowledged); got != alertroutes.StateSent {
		t.Errorf("acknowledged event ledger = %q, want %q", got, alertroutes.StateSent)
	}
}

// TestAHeldEventIsReleasedOnceAStepFires pins ruling R5: a warn page at
// 17:55 is acknowledged at 18:01 (held, the window is shut), the alert
// rises to crit at 18:03 and voids the acknowledgement (held too) and the
// chain resumes, so step 1 fires at 18:18. The tick after it releases the
// held events to the route's channel and the step's.
func TestAHeldEventIsReleasedOnceAStepFires(t *testing.T) {
	env := newFollowEnv(t)
	step := env.secondChannel()
	route := env.businessHoursLadder([]rules.State{rules.StateWarn, rules.StateCrit}, 15*time.Minute, step)
	env.clock.set(afterHours(17, 55))
	alert := env.openAlert(rules.StateWarn)
	env.tickOnce()

	env.clock.set(afterHours(18, 1))
	env.acknowledge(alert)
	env.tickOnce()
	env.clock.set(afterHours(18, 3))
	env.riseVoidingAck(alert, rules.StateCrit)
	env.tickOnce()
	if got := env.eventLedger(alert, alerts.EventAckVoided); got != alertroutes.StateDeferred {
		t.Fatalf("ack_voided event ledger at 18:03 = %q, want %q", got, alertroutes.StateDeferred)
	}

	env.clock.set(afterHours(18, 18))
	env.tickOnce()
	if n := env.deliveriesTo(route, 1); n != 1 {
		t.Fatalf("step 1 fired %d time(s) at 18:18, want 1", n)
	}
	if got := env.itemsTo(step, alert, alerts.EventAckVoided); got != 0 {
		t.Fatalf("ack_voided items to step 1's channel in the tick the step fired = %d, want 0", got)
	}

	env.clock.set(afterHours(18, 19))
	env.tickOnce()

	for _, kind := range []alerts.EventKind{alerts.EventAcknowledged, alerts.EventAckVoided} {
		for _, c := range []struct {
			name    string
			channel uuid.UUID
		}{{"the route's own channel", env.channel}, {"step 1's channel", step}} {
			if got := env.itemsTo(c.channel, alert, kind); got != 1 {
				t.Errorf("%s items to %s = %d, want 1", kind, c.name, got)
			}
		}
		if got := env.eventLedger(alert, kind); got != alertroutes.StateSent {
			t.Errorf("%s event ledger = %q, want %q", kind, got, alertroutes.StateSent)
		}
	}
}

// TestMaintenanceStillHoldsAResolveAfterAStepFired: the breakthrough lifts
// the delivery window alone. A maintenance window opened over the host
// after step 1 fired still holds the resolve (ruling R3).
func TestMaintenanceStillHoldsAResolveAfterAStepFired(t *testing.T) {
	env := newFollowEnv(t)
	step := env.secondChannel()
	env.businessHoursLadder([]rules.State{rules.StateCrit}, 15*time.Minute, step)
	alert := env.pageAt1755()
	env.clock.set(afterHours(18, 10))
	env.tickOnce()

	env.clock.set(afterHours(18, 20))
	env.maintenanceWindow(env.host, afterHours(18, 20), afterHours(20, 0))
	env.clock.set(afterHours(18, 30))
	env.closeAlert(alert)
	env.tickOnce()

	if got := env.closedItems(alert); got != 0 {
		t.Errorf("closed items = %d, want 0", got)
	}
	if got := env.closedLedger(alert); got != alertroutes.StateSuppressed {
		t.Errorf("closed event ledger = %q, want %q", got, alertroutes.StateSuppressed)
	}
}
