package personalnotify

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestAnUnsnoozeAnnouncesAnew: someone ending a snooze announces the alert
// again, whatever was said before.
func TestAnUnsnoozeAnnouncesAnew(t *testing.T) {
	w := newWorld(t, "unsnooze")
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("critical items after the opening = %d, want 1", n)
	}
	w.event(a, "unsnoozed")
	w.clock = w.clock.Add(time.Minute)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 2 {
		t.Fatalf("critical items after the unsnooze = %d, want 2", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_announced WHERE alert_id = $1`, a); n != 1 {
		t.Fatalf("announcement records = %d, want the new one only", n)
	}
}

// goneAlerts answers every alert read with ErrNotFound, as for an alert
// deleted between its event's read and its own.
type goneAlerts struct{ AlertSource }

func (goneAlerts) GetAlert(context.Context, uuid.UUID, uuid.UUID) (alerts.AlertWithHost, error) {
	return alerts.AlertWithHost{}, alerts.ErrNotFound
}

// TestAnEventOfAGoneAlertIsDecidedQuietly: the event is recorded as done
// and nobody is told.
func TestAnEventOfAGoneAlertIsDecidedQuietly(t *testing.T) {
	w := newWorld(t, "gone-alert")
	w.notifier = NewNotifier(w.d, goneAlerts{alerts.NewSQLStore(w.d)}, w.groups, func() time.Time { return w.clock }, nil, nil)
	a := w.alert("crit")
	w.event(a, "opened")
	w.event(a, "severity_raised")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("critical items = %d, want none", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'done'`); n != 2 {
		t.Fatalf("decided events = %d, want both", n)
	}
}

// TestANotifierWithoutItsDatabase: a tick that cannot reach the database
// is logged and the loop carries on; a pass fails at its first statement.
func TestANotifierWithoutItsDatabase(t *testing.T) {
	f := newFixture(t)
	f.d.Close()
	var logged bytes.Buffer
	n := NewNotifier(f.d, nil, nil, nil, nil, slog.New(slog.NewTextHandler(&logged, nil)))
	n.tickSafely(bg)
	if !strings.Contains(logged.String(), "personal notification tick failed") {
		t.Fatalf("log = %q, want the failed tick", logged.String())
	}
	if err := n.Pass(bg, uuid.New()); err == nil || !strings.Contains(err.Error(), "begin personal notification pass") {
		t.Fatalf("Pass() error = %v, want the begin failure", err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	n.Run(ctx, 0) // the default interval; returns at once on an ended context
}
