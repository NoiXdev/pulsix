package personalnotify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// sentMail is one mail the fake sender took.
type sentMail struct{ to, subject, body string }

// senderFake records mails and fails while err is set; it never dials.
type senderFake struct {
	mu   sync.Mutex
	err  error
	sent []sentMail
}

func (s *senderFake) Send(_ context.Context, to, subject, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, sentMail{to, subject, body})
	return nil
}

// queueMail inserts a due mail for user in w's organization, with the
// person's e-mail cell for event on (the dispatcher re-checks it, fix
// round 1, F2).
func (w *world) queueMail(user uuid.UUID, event notifyprefs.Event, subject string) uuid.UUID {
	w.exec(`INSERT INTO personal_notify_prefs (layer, user_id, event, kind, enabled) VALUES ('user', $1, $2, 'email', true) ON CONFLICT DO NOTHING`, user, string(event))
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO personal_notify_mails (id, org_id, user_id, event, subject, link) VALUES ($1, $2, $3, $4, $5::jsonb, 'alerts?host=h')`,
		id, w.org, user, string(event), subject)
	return id
}

func (w *world) mailState(t *testing.T, id uuid.UUID) (status string, attempts int, mailSubject string) {
	t.Helper()
	if err := w.d.Pool().QueryRow(bg, `SELECT status, attempts, mail_subject FROM personal_notify_mails WHERE id = $1`, id).
		Scan(&status, &attempts, &mailSubject); err != nil {
		t.Fatal(err)
	}
	return status, attempts, mailSubject
}

func newMailDispatcher(w *world, s *senderFake) *MailDispatcher {
	return NewMailDispatcher(NewMailSQLStore(w.d), NewMailPrefs(notifyprefs.NewSQLStore(w.d), w.groups), s, "https://pulsix.example.test", nil)
}

func (w *world) dispatch(t *testing.T, d *MailDispatcher) {
	t.Helper()
	if _, err := d.Tick(bg); err != nil {
		t.Fatal(err)
	}
}

// TestMailDispatcherSends: a due mail goes to the account's address in
// the person's language, and the row records it sent with its subject.
func TestMailDispatcherSends(t *testing.T) {
	w := newWorld(t, "send")
	w.exec(`UPDATE users SET locale = 'de' WHERE id = $1`, w.viewer)
	id := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{"host": "web-1", "check": "cpu"}`)
	s := &senderFake{}
	w.dispatch(t, newMailDispatcher(w, s))
	if len(s.sent) != 1 || s.sent[0].to != "send-viewer@example.test" || s.sent[0].subject != "Kritisch: cpu auf web-1 · Org send" {
		t.Fatalf("sent = %+v", s.sent)
	}
	if !strings.Contains(s.sent[0].body, "https://pulsix.example.test/o/send/alerts?host=h") {
		t.Fatalf("body = %s", s.sent[0].body)
	}
	if st, n, subj := w.mailState(t, id); st != "sent" || n != 1 || subj != s.sent[0].subject {
		t.Fatalf("row = %s/%d/%q", st, n, subj)
	}
	// Sent once: a second tick sends nothing.
	w.dispatch(t, newMailDispatcher(w, s))
	if len(s.sent) != 1 {
		t.Fatalf("sent again: %d", len(s.sent))
	}
}

// TestMailDispatcherRetriesThenFails (R2): a failing send is retried on
// the outbox's backoff and fails after notify.MaxAttempts.
func TestMailDispatcherRetriesThenFails(t *testing.T) {
	w := newWorld(t, "retry")
	id := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{"host": "web-1"}`)
	s := &senderFake{err: errors.New("451 try again later")}
	d := newMailDispatcher(w, s)
	w.dispatch(t, d)
	st, n, _ := w.mailState(t, id)
	if st != "pending" || n != 1 {
		t.Fatalf("after one failure: %s/%d", st, n)
	}
	var wait float64
	if err := w.d.Pool().QueryRow(bg, `SELECT extract(epoch FROM due_at - now()) FROM personal_notify_mails WHERE id = $1`, id).Scan(&wait); err != nil {
		t.Fatal(err)
	}
	if want := notify.RetryDelay(1).Seconds(); wait < want-5 || wait > want+1 {
		t.Fatalf("retry in %.0f s, want about %.0f", wait, want)
	}
	for range notify.MaxAttempts - 1 {
		w.exec(`UPDATE personal_notify_mails SET due_at = now() WHERE id = $1`, id)
		w.dispatch(t, d)
	}
	if st, n, _ := w.mailState(t, id); st != "failed" || n != notify.MaxAttempts {
		t.Fatalf("after %d failures: %s/%d", notify.MaxAttempts, st, n)
	}
	if len(s.sent) != 0 {
		t.Fatalf("sent = %+v", s.sent)
	}
}

// TestMailDispatcherFailsAtOnceWithoutSMTP: a mail whose send finds the
// installation's mail gone fails without retrying (R6).
func TestMailDispatcherFailsAtOnceWithoutSMTP(t *testing.T) {
	w := newWorld(t, "gone")
	id := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{}`)
	w.dispatch(t, newMailDispatcher(w, &senderFake{err: fmt.Errorf("load: %w", mail.ErrNotConfigured)}))
	if st, n, _ := w.mailState(t, id); st != "failed" || n != 1 {
		t.Fatalf("row = %s/%d", st, n)
	}
}

// TestMailDispatcherSkipsWhoMayNoLongerSee (R7): permissions are judged
// again at sending — a person whose role no longer allows the event, or
// whose account was deactivated, gets no mail; a person who left the
// organization takes their mails along.
func TestMailDispatcherSkipsWhoMayNoLongerSee(t *testing.T) {
	w := newWorld(t, "perm")
	demoted := w.queueMail(w.operator, notifyprefs.EventRunRequestWaiting, `{"template": "deploy"}`)
	w.exec(`UPDATE org_memberships SET role = 'viewer' WHERE org_id = $1 AND user_id = $2`, w.org, w.operator)
	deactivated := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{}`)
	w.exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, w.viewer)
	s := &senderFake{}
	w.dispatch(t, newMailDispatcher(w, s))
	for name, id := range map[string]uuid.UUID{"demoted": demoted, "deactivated": deactivated} {
		if st, _, _ := w.mailState(t, id); st != "skipped" {
			t.Errorf("%s: status %s, want skipped", name, st)
		}
	}
	if len(s.sent) != 0 {
		t.Fatalf("sent = %+v", s.sent)
	}
	w.queueMail(w.operator, notifyprefs.EventAlertCritical, `{}`)
	w.exec(`DELETE FROM org_memberships WHERE org_id = $1 AND user_id = $2`, w.org, w.operator)
	if n := w.count(`SELECT count(*) FROM personal_notify_mails WHERE user_id = $1`, w.operator); n != 0 {
		t.Fatalf("mails left after leaving: %d", n)
	}
}

// TestMailDispatcherWaitsForAHeldSummary: a summary due later is not
// claimed before its time.
func TestMailDispatcherWaitsForAHeldSummary(t *testing.T) {
	w := newWorld(t, "held")
	id := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{}`)
	w.exec(`UPDATE personal_notify_mails SET summary = true, count = 3, due_at = now() + interval '1 minute' WHERE id = $1`, id)
	s := &senderFake{}
	w.dispatch(t, newMailDispatcher(w, s))
	if len(s.sent) != 0 {
		t.Fatalf("held summary sent early: %+v", s.sent)
	}
	w.exec(`UPDATE personal_notify_mails SET due_at = now() WHERE id = $1`, id)
	w.dispatch(t, newMailDispatcher(w, s))
	if len(s.sent) != 1 || s.sent[0].subject != "3 critical alerts in Org held" {
		t.Fatalf("sent = %+v", s.sent)
	}
}

// TestMailDispatcherEndsStuckRows: a row the claim backstop shuts out is
// failed, as the outbox's FailStuck does.
func TestMailDispatcherEndsStuckRows(t *testing.T) {
	w := newWorld(t, "stuck")
	id := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{}`)
	w.exec(`UPDATE personal_notify_mails SET attempts = 20 WHERE id = $1`, id)
	w.dispatch(t, newMailDispatcher(w, &senderFake{}))
	if st, _, _ := w.mailState(t, id); st != "failed" {
		t.Fatalf("stuck row = %s", st)
	}
}

// TestMailDispatcherDropsAMailTheCellNoLongerWants (fix round 1, F2): the
// person's e-mail cell is resolved again before every attempt, with the
// mail's host's monitoring groups; a mail the person no longer wants —
// queued, held or waiting in its retry backoff — ends cancelled unsent.
func TestMailDispatcherDropsAMailTheCellNoLongerWants(t *testing.T) {
	w := newWorld(t, "unwanted")
	s := &senderFake{err: errors.New("451 try again later")}
	d := newMailDispatcher(w, s)
	retrying := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{"host": "web-1"}`)
	w.dispatch(t, d)
	if st, _, _ := w.mailState(t, retrying); st != "pending" {
		t.Fatalf("after a failure: %s", st)
	}
	// The person turns e-mail off for critical alerts while it waits.
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindEmail, notifyprefs.ValueOff)
	w.exec(`UPDATE personal_notify_mails SET due_at = now() WHERE id = $1`, retrying)
	s.err = nil
	w.dispatch(t, d)
	if st, _, _ := w.mailState(t, retrying); st != "cancelled" {
		t.Fatalf("unwanted retry: %s, want cancelled", st)
	}

	// A monitoring group's cell decides for its host's alerts.
	group := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO monitoring_groups (id, org_id, name, selector, priority) VALUES ($1, $2, 'web', '', 1)`, group, w.org)
	w.groups[w.host] = []notifyprefs.GroupRef{{ID: group, Priority: 1}}
	w.exec(`INSERT INTO personal_notify_prefs (layer, org_id, user_id, group_id, event, kind, enabled) VALUES ('user_group', $1, $2, $3, 'alert_warning', 'email', false)`, w.org, w.operator, group)
	inGroup := w.queueMail(w.operator, notifyprefs.EventAlertWarning, `{"host": "web-1"}`)
	w.exec(`UPDATE personal_notify_mails SET host_id = $2 WHERE id = $1`, inGroup, w.host)
	elsewhere := w.queueMail(w.operator, notifyprefs.EventAlertWarning, `{"host": "db-1"}`)
	w.dispatch(t, d)
	if st, _, _ := w.mailState(t, inGroup); st != "cancelled" {
		t.Fatalf("mail for a host in a group turned off: %s", st)
	}
	if st, _, _ := w.mailState(t, elsewhere); st != "sent" {
		t.Fatalf("mail for a host outside the group: %s", st)
	}
	if len(s.sent) != 1 {
		t.Fatalf("sent = %+v", s.sent)
	}
}
