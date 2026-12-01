package statussubs

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/mail"
)

func (w *world) dispatch(t *testing.T) []sent {
	t.Helper()
	w.due(t)
	if _, err := w.disp.Tick(bg); err != nil {
		t.Fatal(err)
	}
	return w.sender.take()
}

func (w *world) statuses(t *testing.T) string {
	t.Helper()
	var s string
	if err := w.d.Pool().QueryRow(bg, `SELECT coalesce(string_agg(status || ':' || last_error, ',' ORDER BY created_at, id), '') FROM status_page_mails`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestDispatchHeaders (plan R13): event mails carry the RFC 8058 pair and
// an unsubscribe link that works; the confirmation mail carries neither.
func TestDispatchHeaders(t *testing.T) {
	w := newWorld(t, "disp-headers")
	w.subscribe(t, "new@example.com")
	confirm := w.dispatch(t)
	if len(confirm) != 1 || len(confirm[0].headers) != 0 || confirm[0].to != "new@example.com" ||
		!strings.Contains(confirm[0].body, "https://status.example.test/status/disp-headers/confirm?t=") {
		t.Fatalf("confirmation = %+v", confirm)
	}
	id := w.confirmed(t, "reader@example.com")
	w.clock.add(time.Second)
	w.incident(t, "Website down", w.clock.Now())
	w.tick(t)
	got := w.dispatch(t)
	if len(got) != 1 {
		t.Fatalf("sent %d", len(got))
	}
	m := got[0]
	unsub := "https://status.example.test/status/disp-headers/unsubscribe?t=" + w.keys.UnsubscribeToken(id)
	if len(m.headers) != 2 || m.headers[0] != (mail.Header{Name: "List-Unsubscribe", Value: "<" + unsub + ">"}) ||
		m.headers[1] != (mail.Header{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"}) {
		t.Fatalf("headers = %+v", m.headers)
	}
	if m.subject != "[Status disp-headers] Website down: Investigating" || !strings.Contains(m.body, "We are looking into it.") || !strings.Contains(m.body, unsub) {
		t.Fatalf("mail = %q\n%s", m.subject, m.body)
	}
	if err := w.svc.Unsubscribe(bg, strings.TrimPrefix(unsub, "https://status.example.test/status/disp-headers/unsubscribe?t=")); err != nil {
		t.Fatal(err)
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_subscribers WHERE id = $1`, id); n != 0 {
		t.Fatal("the mail's link did not unsubscribe")
	}
}

// TestDispatchSkipsWhatIsNoLongerPublic (plan R13).
func TestDispatchSkipsWhatIsNoLongerPublic(t *testing.T) {
	w := newWorld(t, "disp-skip")
	w.confirmed(t, "a@example.com")
	w.clock.add(time.Second)
	inc, _ := w.incident(t, "Down", w.clock.Now())
	w.tick(t)
	w.exec(t, `DELETE FROM incident_pages WHERE incident_id = $1`, inc)
	if got := w.dispatch(t); len(got) != 0 || w.statuses(t) != "skipped:the incident is no longer on the page" {
		t.Fatalf("sent %d, statuses %s", len(got), w.statuses(t))
	}
	w.exec(t, `DELETE FROM status_page_mails`)
	w.exec(t, `INSERT INTO incident_pages (org_id, incident_id, page_id) VALUES ($1, $2, $3)`, w.org, inc, w.page)
	w.clock.add(time.Second)
	w.update(t, inc, "identified", "x", w.clock.Now())
	w.tick(t)
	w.exec(t, `UPDATE status_pages SET published = false WHERE id = $1`, w.page)
	if got := w.dispatch(t); len(got) != 0 || w.statuses(t) != "skipped:the page no longer offers subscriptions" {
		t.Fatalf("sent %d, statuses %s", len(got), w.statuses(t))
	}
	w.exec(t, `DELETE FROM status_page_mails`)
	w.exec(t, `UPDATE status_pages SET published = true WHERE id = $1`, w.page)
	now := w.clock.Now()
	win := w.window(t, "Upgrade", now.Add(time.Hour), now.Add(2*time.Hour))
	w.tick(t)
	w.exec(t, `DELETE FROM maintenance_window_pages WHERE window_id = $1`, win)
	if got := w.dispatch(t); len(got) != 0 || w.statuses(t) != "skipped:the maintenance is no longer announced" {
		t.Fatalf("sent %d, statuses %s", len(got), w.statuses(t))
	}
}

// TestDispatchRetriesAndGivesUp (plan R1): a failure is retried on the
// outbox's backoff, a missing mail setup fails at once, and the address a
// server quotes never reaches the recorded error.
func TestDispatchRetriesAndGivesUp(t *testing.T) {
	w := newWorld(t, "disp-retry")
	w.subscribe(t, "Quoted@Example.com")
	w.sender.err = &mail.PartialError{Failed: []string{"Quoted@Example.com"}, Err: fmt.Errorf("rcpt to: 550 <quoted@example.com> mailbox full")}
	w.dispatch(t)
	st := w.statuses(t)
	if !strings.HasPrefix(st, "pending:") || strings.Contains(strings.ToLower(st), "quoted@example.com") || !strings.Contains(st, "[address]") {
		t.Fatalf("after a failure: %s", st)
	}
	if n := w.count(t, `SELECT count(*) FROM status_page_mails WHERE due_at > now() + interval '20 seconds'`); n != 1 {
		t.Fatal("the retry is not on the backoff")
	}
	w.sender.err = fmt.Errorf("load: %w", mail.ErrNotConfigured)
	w.dispatch(t)
	if st := w.statuses(t); !strings.HasPrefix(st, "failed:") {
		t.Fatalf("without mail settings: %s", st)
	}
	if !errors.Is(w.sender.err, mail.ErrNotConfigured) {
		t.Fatal("unreachable")
	}
}
