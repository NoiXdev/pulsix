package personalnotify

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// groupsFake answers a host's groups from a map.
type groupsFake map[uuid.UUID][]notifyprefs.GroupRef

func (g groupsFake) GroupsForHost(_ context.Context, _, host uuid.UUID) ([]notifyprefs.GroupRef, error) {
	return g[host], nil
}

// world is one organization with a host, a viewer and an operator.
type world struct {
	fixture
	org, host        uuid.UUID
	viewer, operator uuid.UUID
	alerts           int
	clock            time.Time
	groups           groupsFake
	notifier         *Notifier
	prefs            *notifyprefs.Service
	inbox            *Inbox
}

func newWorld(t *testing.T, slug string) *world {
	return worldOn(newFixture(t), slug)
}

// worldOn is newWorld on f's database, for several organizations on one
// (the failure sweeps).
func worldOn(f fixture, slug string) *world {
	w := &world{fixture: f, groups: groupsFake{}}
	w.org = f.org(slug)
	w.host = f.host(w.org, f.zone(w.org), "web-1")
	w.viewer, w.operator = f.user(slug+"-viewer@example.test"), f.user(slug+"-op@example.test")
	f.member(w.org, w.viewer, "viewer")
	f.member(w.org, w.operator, "operator")
	w.clock = time.Now()
	w.notifier = NewNotifier(f.d, alerts.NewSQLStore(f.d), w.groups, func() time.Time { return w.clock }, nil, nil)
	w.prefs = notifyprefs.NewService(notifyprefs.NewSQLStore(f.d), notifyprefs.KindInApp)
	w.inbox = NewInbox(NewSQLStore(f.d), nil)
	return w
}

func (w *world) alert(severity string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.alerts++
	w.exec(`INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, $3, 'tuple', 'cpu', $5, now(), $4, $4, now())`, id, w.org, w.host, severity, fmt.Sprintf("m%d", w.alerts))
	return id
}

func (w *world) event(alert uuid.UUID, kind string) {
	w.exec(`INSERT INTO alert_events (org_id, alert_id, at, kind) VALUES ($1, $2, now() - interval '2 hours', $3)`, w.org, alert, kind)
}

func (w *world) pass(t *testing.T) {
	t.Helper()
	if err := w.notifier.Tick(bg); err != nil {
		t.Fatal(err)
	}
}

func (w *world) items(user uuid.UUID, event notifyprefs.Event) int {
	return w.count(`SELECT count(*) FROM personal_notify_items WHERE user_id = $1 AND org_id = $2 AND event = $3`, user, w.org, string(event))
}

func (w *world) set(t *testing.T, user uuid.UUID, sc notifyprefs.Scope, e notifyprefs.Event, v notifyprefs.Value) {
	t.Helper()
	if err := w.prefs.SetCell(bg, user, sc, notifyprefs.Cell{Event: e, Kind: notifyprefs.KindInApp}, v); err != nil {
		t.Fatal(err)
	}
}

// TestPassIgnoresEventsRecordedBeforeTheUpgrade: an event without
// recorded_at (written before 00156) is never read; one written now is
// announced, by the time it was written, not by its own `at` (plan R8).
func TestPassIgnoresEventsRecordedBeforeTheUpgrade(t *testing.T) {
	w := newWorld(t, "upgrade")
	old := w.alert("crit")
	w.exec(`INSERT INTO alert_events (org_id, alert_id, at, kind, recorded_at) VALUES ($1, $2, now(), 'opened', NULL)`, w.org, old)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("history announced: %d items", n)
	}
	fresh := w.alert("crit")
	w.event(fresh, "opened")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("new alert: %d items", n)
	}
	page, err := w.inbox.List(bg, w.viewer, "upgrade", 0)
	if err != nil {
		t.Fatal(err)
	}
	it := page.Items[0]
	if it.Subject != (Subject{Host: "web-1", Check: "cpu", Severity: "crit"}) || it.Link != "alerts?host="+w.host.String() {
		t.Fatalf("item = %+v", it)
	}
	// Decided once: a second pass adds nothing.
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after a second pass: %d items", n)
	}
}

// TestPassAnnouncesByRoleAndCell: the defaults announce critical alerts
// to every reader, warnings to nobody until the person turns them on, and
// one alert's opening and severity rise in one pass make one item.
func TestPassAnnouncesByRoleAndCell(t *testing.T) {
	w := newWorld(t, "cells")
	w.set(t, w.operator, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.EventAlertWarning, notifyprefs.ValueOn)
	warn := w.alert("warn")
	w.event(warn, "opened")
	crit := w.alert("crit")
	w.event(crit, "opened")
	w.event(crit, "severity_raised")
	w.pass(t)
	if a, b := w.items(w.viewer, notifyprefs.EventAlertCritical), w.items(w.operator, notifyprefs.EventAlertCritical); a != 1 || b != 1 {
		t.Fatalf("critical items: viewer %d, operator %d", a, b)
	}
	if a, b := w.items(w.viewer, notifyprefs.EventAlertWarning), w.items(w.operator, notifyprefs.EventAlertWarning); a != 0 || b != 1 {
		t.Fatalf("warning items: viewer %d, operator %d", a, b)
	}
}

// TestPassHoldsAMutedAlertAndAnnouncesItWhenTheMuteEnds: a snoozed alert
// tells nobody; when the snooze has passed and the alert is still open it
// is announced as if it had just opened (plan R9).
func TestPassHoldsAMutedAlertAndAnnouncesItWhenTheMuteEnds(t *testing.T) {
	w := newWorld(t, "muted")
	a := w.alert("crit")
	w.exec(`UPDATE alerts SET snoozed_until = now() + interval '1 hour' WHERE id = $1`, a)
	w.event(a, "opened")
	w.pass(t)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("muted alert announced: %d", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'held'`); n != 1 {
		t.Fatalf("held rows = %d", n)
	}
	w.exec(`UPDATE alerts SET snoozed_until = now() - interval '1 minute' WHERE id = $1`, a)
	// Held announcements are re-checked once a minute (HeldInterval).
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("re-checked within the interval: %d items", n)
	}
	w.clock = w.clock.Add(HeldInterval)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after the mute: %d items", n)
	}
	// A held announcement whose alert closed expires and says nothing.
	b := w.alert("crit")
	w.exec(`UPDATE alerts SET snoozed_until = now() + interval '1 hour' WHERE id = $1`, b)
	w.event(b, "opened")
	w.pass(t)
	w.exec(`UPDATE alerts SET closed_at = now(), closed_reason = 'resolved' WHERE id = $1`, b)
	w.clock = w.clock.Add(HeldInterval)
	w.pass(t)
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'expired'`); n != 1 {
		t.Fatalf("expired rows = %d", n)
	}
}

// TestResolvedGoesOnlyToTheTold: the resolve reaches the persons told
// about the alert who want resolves, not a person who was never told.
func TestResolvedGoesOnlyToTheTold(t *testing.T) {
	w := newWorld(t, "told")
	w.set(t, w.operator, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.EventAlertCritical, notifyprefs.ValueOff)
	for _, u := range []uuid.UUID{w.viewer, w.operator} {
		w.set(t, u, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.EventAlertResolved, notifyprefs.ValueOn)
	}
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	w.exec(`UPDATE alerts SET closed_at = now(), closed_reason = 'resolved' WHERE id = $1`, a)
	w.event(a, "closed")
	w.pass(t)
	if v, o := w.items(w.viewer, notifyprefs.EventAlertResolved), w.items(w.operator, notifyprefs.EventAlertResolved); v != 1 || o != 0 {
		t.Fatalf("resolved items: viewer %d, operator %d", v, o)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_told`); n != 0 {
		t.Fatalf("told rows left = %d", n)
	}
}

// TestAcknowledgedAlertGetsOnlyTheResolve: while an acknowledgement
// covers the alert's severity a rise within it tells nobody, and the
// resolve still reaches the told, even while the alert is muted (R21).
func TestAcknowledgedAlertGetsOnlyTheResolve(t *testing.T) {
	w := newWorld(t, "acked")
	w.set(t, w.viewer, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.EventAlertResolved, notifyprefs.ValueOn)
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	// Acknowledged at crit: a dip to warn and a rise back stay covered.
	w.exec(`UPDATE alerts SET acknowledged_at = now(), acknowledged_by = $2, acknowledged_severity = 'crit' WHERE id = $1`, a, w.viewer)
	w.event(a, "severity_raised")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("covered alert announced again: %d critical items", n)
	}
	w.exec(`UPDATE alerts SET snoozed_until = now() + interval '1 hour', closed_at = now(), closed_reason = 'resolved' WHERE id = $1`, a)
	w.event(a, "closed")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertResolved); n != 1 {
		t.Fatalf("resolve items = %d", n)
	}
}

// TestARisePastTheAcknowledgementAnnounces (fix round 1, F1): an
// acknowledgement at warn does not cover a rise to crit — the rise voids
// it (acknowledged_severity cleared, acknowledged_at kept) — so the rise
// is announced to who wants critical alerts.
func TestARisePastTheAcknowledgementAnnounces(t *testing.T) {
	w := newWorld(t, "overtaken")
	w.set(t, w.viewer, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.EventAlertWarning, notifyprefs.ValueOn)
	a := w.alert("warn")
	w.event(a, "opened")
	w.pass(t)
	w.exec(`UPDATE alerts SET acknowledged_at = now(), acknowledged_by = $2, acknowledged_severity = 'warn' WHERE id = $1`, a, w.viewer)
	// What RaiseAlertSeverity does: severity up, the acknowledgement voided.
	w.exec(`UPDATE alerts SET severity = 'crit', peak_severity = 'crit', acknowledged_severity = NULL WHERE id = $1`, a)
	w.event(a, "severity_raised")
	w.event(a, "ack_voided")
	w.pass(t)
	if v, o := w.items(w.viewer, notifyprefs.EventAlertCritical), w.items(w.operator, notifyprefs.EventAlertCritical); v != 1 || o != 1 {
		t.Fatalf("the rise reached viewer %d, operator %d", v, o)
	}
}

// TestHeldOpeningAndALaterRiseAnnounceOnce (fix round 1, F6): an opening
// held for a mute and a rise announced after the mute ended, in another
// pass, make one announcement per severity.
func TestHeldOpeningAndALaterRiseAnnounceOnce(t *testing.T) {
	w := newWorld(t, "dedupe")
	a := w.alert("crit")
	w.exec(`UPDATE alerts SET snoozed_until = now() + interval '1 hour' WHERE id = $1`, a)
	w.event(a, "opened")
	w.pass(t)
	w.exec(`UPDATE alerts SET snoozed_until = now() - interval '1 minute' WHERE id = $1`, a)
	w.event(a, "severity_raised")
	w.pass(t) // the held re-check is not due: the rise announces
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after the rise: %d items", n)
	}
	w.clock = w.clock.Add(HeldInterval)
	w.pass(t) // the held opening is re-checked: already announced at crit
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after the held re-check: %d items", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'held'`); n != 0 {
		t.Fatalf("held rows left = %d", n)
	}
}

// TestPassResolvesTheGroupLayer: the host's highest-priority group the
// person set decides; a group cell turned off silences a critical alert.
func TestPassResolvesTheGroupLayer(t *testing.T) {
	w := newWorld(t, "groups")
	lo, hi := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO monitoring_groups (id, org_id, name, selector, priority) VALUES ($1, $3, 'lo', '', 1), ($2, $3, 'hi', '', 5)`, lo, hi, w.org)
	w.groups[w.host] = []notifyprefs.GroupRef{{ID: lo, Priority: 1}, {ID: hi, Priority: 5}}
	w.set(t, w.viewer, notifyprefs.Scope{Layer: notifyprefs.LayerUserGroup, OrgID: w.org, GroupID: lo}, notifyprefs.EventAlertCritical, notifyprefs.ValueOn)
	w.set(t, w.viewer, notifyprefs.Scope{Layer: notifyprefs.LayerUserGroup, OrgID: w.org, GroupID: hi}, notifyprefs.EventAlertCritical, notifyprefs.ValueOff)
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	if v, o := w.items(w.viewer, notifyprefs.EventAlertCritical), w.items(w.operator, notifyprefs.EventAlertCritical); v != 0 || o != 1 {
		t.Fatalf("critical items: viewer %d, operator %d", v, o)
	}
}

// TestQueuedNoticesFanOut: a waiting run request reaches who may approve,
// waiting devices who holds devices.approve (the extra included), a
// failed run everyone who may read runs unless they turned it off (the
// built-in default is on, an explicit off wins); a deactivated member
// hears nothing.
func TestQueuedNoticesFanOut(t *testing.T) {
	w := newWorld(t, "queue")
	extra, gone := w.user("queue-extra@example.test"), w.user("queue-gone@example.test")
	w.member(w.org, extra, "viewer")
	w.member(w.org, gone, "owner")
	w.exec(`INSERT INTO org_member_permissions (org_id, user_id, permission) VALUES ($1, $2, 'devices.approve')`, w.org, extra)
	w.exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, gone)
	queue := NewQueue(w.d)
	for _, n := range []Notice{
		{Event: notifyprefs.EventRunRequestWaiting, Subject: Subject{RequestKind: "run", Template: "deploy"}, Link: "runs/requests/x"},
		{Event: notifyprefs.EventDeviceWaiting, Subject: Subject{Devices: 3}, Link: "agents#waiting"},
	} {
		if err := queue.Enqueue(bg, w.org, n); err != nil {
			t.Fatal(err)
		}
	}
	playbook, tpl := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO playbooks (id, org_id, source, inline) VALUES ($1, $2, 'editor', '- hosts: all')`, playbook, w.org)
	w.exec(`INSERT INTO job_templates (id, org_id, name, playbook_id, scope) VALUES ($1, $2, 'deploy', $3, '{}')`, tpl, w.org, playbook)
	w.set(t, w.viewer, notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: w.org}, notifyprefs.EventRunFailed, notifyprefs.ValueOff)
	run := uuid.Must(uuid.NewV7())
	if err := queue.RunGroupFinished(bg, jobs.RunGroupResult{OrgID: w.org, FirstJobID: run, TemplateID: &tpl, Status: jobs.StatusFailed}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []jobs.RunGroupResult{
		{OrgID: w.org, Status: jobs.StatusSucceeded}, {OrgID: w.org, Status: jobs.StatusCancelled}, {OrgID: w.org, Status: jobs.StatusFailed, CheckMode: true},
	} {
		if err := queue.RunGroupFinished(bg, r); err != nil {
			t.Fatal(err)
		}
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_queue`); n != 3 {
		t.Fatalf("queued = %d, want 3", n)
	}
	w.pass(t)
	checks := []struct {
		user  uuid.UUID
		event notifyprefs.Event
		want  int
	}{
		{w.operator, notifyprefs.EventRunRequestWaiting, 1}, {w.viewer, notifyprefs.EventRunRequestWaiting, 0},
		{w.operator, notifyprefs.EventDeviceWaiting, 1}, {extra, notifyprefs.EventDeviceWaiting, 1}, {w.viewer, notifyprefs.EventDeviceWaiting, 0},
		{w.viewer, notifyprefs.EventRunFailed, 0}, {w.operator, notifyprefs.EventRunFailed, 1},
		{gone, notifyprefs.EventRunRequestWaiting, 0},
	}
	for _, c := range checks {
		if got := w.items(c.user, c.event); got != c.want {
			t.Errorf("%s for %v: %d items, want %d", c.event, c.user, got, c.want)
		}
	}
	page, _ := w.inbox.List(bg, w.operator, "queue", 0)
	var failed []Item
	for _, it := range page.Items {
		if it.Event == notifyprefs.EventRunFailed {
			failed = append(failed, it)
		}
	}
	if len(failed) != 1 || failed[0].Subject.Template != "deploy" || failed[0].Link != "runs/"+run.String() {
		t.Fatalf("run failed item = %+v", failed)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_queue`); n != 0 {
		t.Fatalf("queue left = %d", n)
	}
}

// TestTwoManagersMakeOneItem: passes racing over one organization write
// each item once (the advisory lock).
func TestTwoManagersMakeOneItem(t *testing.T) {
	w := newWorld(t, "race")
	a := w.alert("crit")
	w.event(a, "opened")
	other := NewNotifier(w.d, alerts.NewSQLStore(w.d), w.groups, nil, nil, nil)
	var wg sync.WaitGroup
	for _, n := range []*Notifier{w.notifier, other, w.notifier, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = n.Pass(bg, w.org)
		}()
	}
	wg.Wait()
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("items = %d, want 1", n)
	}
}

// TestReaperPrunesTheLedger: decided rows past twice the lookback go,
// held rows stay.
func TestReaperPrunesTheLedger(t *testing.T) {
	w := newWorld(t, "ledger")
	a := w.alert("crit")
	w.event(a, "opened")
	w.event(a, "acknowledged")
	w.pass(t)
	w.exec(`UPDATE personal_notify_alert_state SET decided_at = now() - interval '3 days'`)
	ev := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO alert_events (id, org_id, alert_id, at, kind) VALUES ($1, $2, $3, now(), 'unsnoozed')`, ev, w.org, a)
	w.exec(`INSERT INTO personal_notify_alert_state (org_id, alert_event_id, state, decided_at) VALUES ($1, $2, 'held', now() - interval '3 days')`, w.org, ev)
	if err := NewReaper(gen.New(w.d), nil, 0, nil, nil).Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state`); n != 1 {
		t.Fatalf("ledger rows = %d, want the held one", n)
	}
}

// TestASnoozeThatEndsByItselfAnnouncesAnew (fix round 2, N2): a snooze
// that expires on its own ends a mute like an unsnooze does, so a rise
// held during it is announced although the alert was announced at that
// severity before the snooze.
func TestASnoozeThatEndsByItselfAnnouncesAnew(t *testing.T) {
	w := newWorld(t, "snooze-ends")
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	t0 := w.clock
	w.exec(`UPDATE alerts SET snoozed_until = $2 WHERE id = $1`, a, t0.Add(30*time.Minute))
	w.event(a, "severity_raised") // a dip to warn and a rise back, while snoozed
	w.clock = t0.Add(time.Minute)
	w.pass(t)
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'held'`); n != 1 {
		t.Fatalf("held rows during the snooze = %d", n)
	}
	w.clock = t0.Add(31*time.Minute + HeldInterval)
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 2 {
		t.Fatalf("critical items = %d, want the opening and the rise after the snooze", n)
	}
}

// TestAWindowThatEndsAnnouncesAnew: a silence or a maintenance window
// that ends with the alert still open ends a mute like a snooze, so a rise
// held during it is announced although the alert was announced at that
// severity before the window (the window's end through
// alerts.LatestCoverageEnd).
func TestAWindowThatEndsAnnouncesAnew(t *testing.T) {
	for _, reason := range []string{"silence", "maintenance"} {
		t.Run(reason, func(t *testing.T) {
			w := newWorld(t, "window-"+reason)
			a := w.alert("crit")
			w.event(a, "opened")
			w.pass(t)
			t0 := w.clock
			w.exec(`INSERT INTO maintenance_windows (id, org_id, name, target_kind, host_id, starts_at, ends_at, reason, created_at, updated_at)
				VALUES ($1, $2, $3, 'host', $4, $5, $6, $7, $5, $5)`,
				uuid.Must(uuid.NewV7()), w.org, "w-"+reason, w.host, t0.Add(time.Minute), t0.Add(30*time.Minute), reason)
			w.event(a, "severity_raised") // a dip and a rise back, under the window
			w.clock = t0.Add(2 * time.Minute)
			w.pass(t)
			if n := w.count(`SELECT count(*) FROM personal_notify_alert_state WHERE state = 'held'`); n != 1 {
				t.Fatalf("held rows under the window = %d", n)
			}
			w.clock = t0.Add(31*time.Minute + HeldInterval)
			w.pass(t)
			if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 2 {
				t.Fatalf("critical items = %d, want the opening and the rise after the window", n)
			}
		})
	}
}
