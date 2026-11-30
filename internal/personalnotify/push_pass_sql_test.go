package personalnotify

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// pushWorld is a world whose notifier queues browser pushes.
func pushWorld(t *testing.T, slug string) *world {
	w := newWorld(t, slug)
	w.notifier.SetPush(true)
	return w
}

// browser subscribes a browser of user to push and returns its id.
func (w *world) browser(user uuid.UUID) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth)
		VALUES ($1, $2, $3, decode(repeat('04', 65), 'hex'), decode(repeat('01', 16), 'hex'))`, id, user, "https://push.example.test/"+id.String())
	return id
}

func (w *world) pushes(browser uuid.UUID, event notifyprefs.Event) int {
	return w.count(`SELECT count(*) FROM personal_notify_pushes WHERE subscription_id = $1 AND org_id = $2 AND event = $3`, browser, w.org, string(event))
}

// TestPushGoesToEveryBrowserByDefault: a critical alert is pushed to
// every browser a person turned push on in (the installation default,
// R17); a person without a browser gets no row and is not told by push;
// a warning is not pushed by default; nothing is pushed while push is off
// (R13).
func TestPushGoesToEveryBrowserByDefault(t *testing.T) {
	w := pushWorld(t, "pushdefault")
	laptop, phone := w.browser(w.viewer), w.browser(w.viewer)
	w.set(t, w.operator, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.EventAlertCritical, notifyprefs.ValueOff)
	a := w.alert("crit")
	w.event(a, "opened")
	w.event(w.alert("warn"), "opened")
	w.pass(t)
	for name, b := range map[string]uuid.UUID{"laptop": laptop, "phone": phone} {
		if n := w.pushes(b, notifyprefs.EventAlertCritical); n != 1 {
			t.Errorf("%s: %d critical pushes", name, n)
		}
		if n := w.pushes(b, notifyprefs.EventAlertWarning); n != 0 {
			t.Errorf("%s: %d warning pushes by default", name, n)
		}
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_told WHERE alert_id = $1 AND user_id = $2`, a, w.operator); n != 0 {
		t.Errorf("the operator, without a browser or an in-app cell, was told")
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_pushes WHERE user_id = $1`, w.operator); n != 0 {
		t.Errorf("pushes for a person without a browser: %d", n)
	}

	w.notifier.SetPush(false)
	w.event(w.alert("crit"), "opened")
	w.pass(t)
	if n := w.pushes(laptop, notifyprefs.EventAlertCritical); n != 1 {
		t.Errorf("pushes while push is off: %d", n)
	}
}

// TestPushFollowsTheInAppDecisions: the push path takes the pass's
// decisions (R7): a muted alert is held and pushed when the mute ends; a
// push alone makes its person told, and the resolve goes to them.
func TestPushFollowsTheInAppDecisions(t *testing.T) {
	w := pushWorld(t, "pushsame")
	b := w.browser(w.viewer)
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindInApp, notifyprefs.ValueOff)
	w.setKind(t, w.viewer, notifyprefs.EventAlertResolved, notifyprefs.KindPush, notifyprefs.ValueOn)
	a := w.alert("crit")
	w.exec(`UPDATE alerts SET snoozed_until = now() + interval '1 hour' WHERE id = $1`, a)
	w.event(a, "opened")
	w.pass(t)
	if n := w.pushes(b, notifyprefs.EventAlertCritical); n != 0 {
		t.Fatalf("muted alert pushed: %d", n)
	}
	w.exec(`UPDATE alerts SET snoozed_until = now() - interval '1 minute' WHERE id = $1`, a)
	w.clock = w.clock.Add(HeldInterval)
	w.pass(t)
	if n := w.pushes(b, notifyprefs.EventAlertCritical); n != 1 {
		t.Fatalf("after the mute: %d pushes", n)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_alert_told WHERE alert_id = $1 AND user_id = $2`, a, w.viewer); n != 1 {
		t.Fatal("a push alone did not record the viewer as told")
	}
	w.exec(`UPDATE alerts SET closed_at = now(), closed_reason = 'resolved' WHERE id = $1`, a)
	w.event(a, "closed")
	w.pass(t)
	if n := w.pushes(b, notifyprefs.EventAlertResolved); n != 1 {
		t.Fatalf("resolve pushes: %d", n)
	}
}

// TestPushBurstPerBrowser: notices of one pass go as one summary per
// browser at once; a later one within the window waits as a pending
// summary (4.44b R5 per browser).
func TestPushBurstPerBrowser(t *testing.T) {
	w := pushWorld(t, "pushburst")
	laptop, phone := w.browser(w.viewer), w.browser(w.viewer)
	for range 3 {
		w.event(w.alert("crit"), "opened")
	}
	w.pass(t)
	for _, b := range []uuid.UUID{laptop, phone} {
		if n := w.count(`SELECT count(*) FROM personal_notify_pushes WHERE subscription_id = $1 AND summary AND count = 3 AND due_at <= now() + interval '1 second'`, b); n != 1 {
			t.Fatalf("browser %s: no summary of 3 due now", b)
		}
	}
	w.exec(`UPDATE personal_notify_pushes SET status = 'sent', attempts = 1, finished_at = now()`)
	w.event(w.alert("crit"), "opened")
	w.pass(t)
	var wait float64
	if err := w.d.Pool().QueryRow(bg, `SELECT extract(epoch FROM due_at - now()) FROM personal_notify_pushes WHERE subscription_id = $1 AND status = 'pending'`, laptop).Scan(&wait); err != nil {
		t.Fatal(err)
	}
	if d := time.Duration(wait * float64(time.Second)); d < BurstWindow-5*time.Second || d > BurstWindow+time.Second {
		t.Fatalf("the later notice is due in %v, want about one window", d)
	}
}

// TestReaperDropsUnconfirmedBrowsers (4.44c fix round 1, F7): a browser no
// page load confirmed for BrowserConfirmKeep goes, with its pushes; a
// recently confirmed one stays.
func TestReaperDropsUnconfirmedBrowsers(t *testing.T) {
	w := newWorld(t, "pushreap")
	stale, fresh := w.browser(w.viewer), w.browser(w.viewer)
	w.queuePush(w.viewer, stale, notifyprefs.EventAlertCritical, `{}`)
	w.exec(`UPDATE push_subscriptions SET confirmed_at = now() - interval '31 days' WHERE id = $1`, stale)
	w.exec(`UPDATE push_subscriptions SET confirmed_at = now() - interval '29 days' WHERE id = $1`, fresh)
	if err := NewReaper(gen.New(w.d), nil, 0, nil, nil).Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM push_subscriptions WHERE id = $1`, stale); n != 0 {
		t.Error("an unconfirmed browser stayed")
	}
	if n := w.count(`SELECT count(*) FROM push_subscriptions WHERE id = $1`, fresh); n != 1 {
		t.Error("a confirmed browser went")
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_pushes WHERE subscription_id = $1`, stale); n != 0 {
		t.Error("the unconfirmed browser's pushes stayed")
	}
}
