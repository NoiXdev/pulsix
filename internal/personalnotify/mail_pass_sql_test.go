package personalnotify

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// mailReady is the notifier's readiness fake: the installation's mail
// settings are configured when ok.
type mailReady struct {
	ok    bool
	err   error
	asked int
}

func (m *mailReady) Ready(context.Context) (bool, error) {
	m.asked++
	return m.ok, m.err
}

// mailWorld is a world whose notifier may queue mails.
func mailWorld(t *testing.T, slug string) (*world, *mailReady) {
	w := newWorld(t, slug)
	r := &mailReady{ok: true}
	w.notifier.SetMail(r)
	return w, r
}

// setKind writes one of user's cells of any kind at the person layer.
func (w *world) setKind(t *testing.T, user uuid.UUID, e notifyprefs.Event, k notifyprefs.Kind, v notifyprefs.Value) {
	t.Helper()
	svc := notifyprefs.NewService(notifyprefs.NewSQLStore(w.d), notifyprefs.KindInApp, notifyprefs.KindEmail, notifyprefs.KindPush)
	if err := svc.SetCell(bg, user, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.Cell{Event: e, Kind: k}, v); err != nil {
		t.Fatal(err)
	}
}

func (w *world) mails(user uuid.UUID, event notifyprefs.Event) int {
	return w.count(`SELECT count(*) FROM personal_notify_mails WHERE user_id = $1 AND org_id = $2 AND event = $3`, user, w.org, string(event))
}

// TestNoMailByDefault: with mail set up and nobody having chosen e-mail,
// an alert makes in-app items and no mail (spec "E-mail: off"; R10).
func TestNoMailByDefault(t *testing.T) {
	w, _ := mailWorld(t, "nomail")
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	if n := w.items(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("in-app items = %d", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_mails`); n != 0 {
		t.Fatalf("mails queued by default: %d", n)
	}
}

// TestNoMailWithoutSMTP: a person who chose e-mail gets none while the
// installation's mail is not set up, or its settings cannot be read; the
// in-app path is untouched and only in-app recipients count as told (R6).
func TestNoMailWithoutSMTP(t *testing.T) {
	w, ready := mailWorld(t, "nosmtp")
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindInApp, notifyprefs.ValueOff)
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindEmail, notifyprefs.ValueOn)
	ready.ok = false
	a := w.alert("crit")
	w.event(a, "opened")
	w.pass(t)
	ready.ok, ready.err = true, errors.New("settings unreadable")
	b := w.alert("crit")
	w.event(b, "opened")
	w.pass(t)
	if n := w.mails(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("mails without SMTP: %d", n)
	}
	if n := w.items(w.operator, notifyprefs.EventAlertCritical); n != 2 {
		t.Fatalf("operator's in-app items = %d", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_told WHERE user_id = $1`, w.viewer); n != 0 {
		t.Fatalf("viewer told without a mail: %d", n)
	}
	// Nobody wants mail: the settings are not even asked.
	ready.asked = 0
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindEmail, notifyprefs.ValueInherit)
	c := w.alert("crit")
	w.event(c, "opened")
	w.pass(t)
	if ready.asked != 0 {
		t.Fatalf("mail readiness asked %d times with nobody wanting mail", ready.asked)
	}
}

// TestMailFollowsTheInAppDecisions: the mail path takes the pass's
// decisions (R3): a muted alert is held and mailed when the mute ends, an
// acknowledged rise is not mailed, and the resolve is mailed to the told
// persons who want resolves by mail, never to someone never told. A mail
// alone makes its person told (R4).
func TestMailFollowsTheInAppDecisions(t *testing.T) {
	w, _ := mailWorld(t, "same")
	// The viewer hears about critical alerts by mail only.
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindInApp, notifyprefs.ValueOff)
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindEmail, notifyprefs.ValueOn)
	w.setKind(t, w.viewer, notifyprefs.EventAlertResolved, notifyprefs.KindEmail, notifyprefs.ValueOn)
	// The operator wants resolves by mail but is never told.
	w.setKind(t, w.operator, notifyprefs.EventAlertCritical, notifyprefs.KindInApp, notifyprefs.ValueOff)
	w.setKind(t, w.operator, notifyprefs.EventAlertResolved, notifyprefs.KindEmail, notifyprefs.ValueOn)

	a := w.alert("crit")
	w.exec(`UPDATE alerts SET snoozed_until = now() + interval '1 hour' WHERE id = $1`, a)
	w.event(a, "opened")
	w.pass(t)
	if n := w.mails(w.viewer, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("muted alert mailed: %d", n)
	}
	w.exec(`UPDATE alerts SET snoozed_until = now() - interval '1 minute' WHERE id = $1`, a)
	w.clock = w.clock.Add(HeldInterval)
	w.pass(t)
	if n := w.mails(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after the mute: %d mails", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_told WHERE alert_id = $1 AND user_id = $2`, a, w.viewer); n != 1 {
		t.Fatalf("a mail alone did not record the viewer as told")
	}
	w.exec(`UPDATE alerts SET acknowledged_at = now(), acknowledged_by = $2, acknowledged_severity = 'crit' WHERE id = $1`, a, w.viewer)
	w.event(a, "severity_raised")
	w.pass(t)
	if n := w.mails(w.viewer, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("acknowledged alert mailed again: %d", n)
	}
	w.exec(`UPDATE alerts SET closed_at = now(), closed_reason = 'resolved' WHERE id = $1`, a)
	w.event(a, "closed")
	w.pass(t)
	if v, o := w.mails(w.viewer, notifyprefs.EventAlertResolved), w.mails(w.operator, notifyprefs.EventAlertResolved); v != 1 || o != 0 {
		t.Fatalf("resolve mails: viewer %d, operator %d", v, o)
	}
	if n := w.items(w.viewer, notifyprefs.EventAlertResolved); n != 0 {
		t.Fatalf("resolve went in app against the viewer's cell: %d", n)
	}
}

// TestMailBurstFoldsIntoOnePendingSummary (R5): notices of one pass go as
// one summary at once; a notice within the window after it waits as a
// pending summary due one window later, which gathers what follows; a
// claimed summary gathers nothing more; device notices never fold.
func TestMailBurstFoldsIntoOnePendingSummary(t *testing.T) {
	w, _ := mailWorld(t, "burst")
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindEmail, notifyprefs.ValueOn)
	open := func(n int) {
		for range n {
			w.event(w.alert("crit"), "opened")
		}
		w.pass(t)
	}
	type row struct {
		summary bool
		count   int
		dueIn   time.Duration
	}
	rows := func() []row {
		r, err := w.d.Pool().Query(bg, `SELECT summary, count, extract(epoch FROM due_at - now())::float8
			FROM personal_notify_mails WHERE user_id = $1 ORDER BY due_at, created_at`, w.viewer)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var out []row
		for r.Next() {
			var x row
			var secs float64
			if err := r.Scan(&x.summary, &x.count, &secs); err != nil {
				t.Fatal(err)
			}
			x.dueIn = time.Duration(secs * float64(time.Second))
			out = append(out, x)
		}
		return out
	}
	open(4)
	got := rows()
	if len(got) != 1 || !got[0].summary || got[0].count != 4 || got[0].dueIn > time.Second {
		t.Fatalf("one pass of four: %+v, want one summary of 4 due now", got)
	}
	// The dispatcher sends it.
	w.exec(`UPDATE personal_notify_mails SET status = 'sent', attempts = 1, finished_at = now() WHERE user_id = $1`, w.viewer)
	open(1)
	open(2)
	got = rows()
	if len(got) != 2 || got[1].count != 3 || got[1].dueIn < BurstWindow-5*time.Second || got[1].dueIn > BurstWindow+time.Second {
		t.Fatalf("later notices: %+v, want a pending summary of 3 due one window after the first", got)
	}
	// Once claimed, the summary takes nothing more: a new one starts.
	w.exec(`UPDATE personal_notify_mails SET attempts = 1, locked_until = now() + interval '1 minute' WHERE user_id = $1 AND count = 3`, w.viewer)
	open(1)
	if got = rows(); len(got) != 3 || got[2].count != 1 {
		t.Fatalf("after the claim: %+v, want a third mail", got)
	}

	// Device notices are each their own mail.
	w.setKind(t, w.operator, notifyprefs.EventDeviceWaiting, notifyprefs.KindEmail, notifyprefs.ValueOn)
	queue := NewQueue(w.d)
	for range 2 {
		if err := queue.Enqueue(bg, w.org, Notice{Event: notifyprefs.EventDeviceWaiting, Subject: Subject{Devices: 2}, Link: "agents#waiting"}); err != nil {
			t.Fatal(err)
		}
	}
	w.pass(t)
	if n := w.count(`SELECT count(*) FROM personal_notify_mails WHERE user_id = $1 AND NOT summary AND count = 1`, w.operator); n != 1 {
		t.Fatalf("device mails = %d, want one (the two notices are batched into one)", n)
	}
	// A second device notice within the burst window of the first mail
	// (its 15-minute batch interval moved aside) is a mail of its own, due
	// at once: device mails never fold (4.44a F3, fix round 1, F5).
	w.exec(`UPDATE personal_notify_org_state SET devices_announced_at = now() - interval '1 hour' WHERE org_id = $1`, w.org)
	if err := queue.Enqueue(bg, w.org, Notice{Event: notifyprefs.EventDeviceWaiting, Subject: Subject{Devices: 1}, Link: "agents#waiting"}); err != nil {
		t.Fatal(err)
	}
	w.clock = w.clock.Add(time.Second)
	w.pass(t)
	if n := w.count(`SELECT count(*) FROM personal_notify_mails WHERE user_id = $1 AND event = 'device_waiting'
		AND NOT summary AND count = 1 AND due_at <= now() + interval '1 second'`, w.operator); n != 2 {
		t.Fatalf("device mails due now = %d, want 2", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_mails WHERE user_id = $1 AND event = 'device_waiting' AND summary`, w.operator); n != 0 {
		t.Fatalf("device mails folded into a summary: %d", n)
	}
}
