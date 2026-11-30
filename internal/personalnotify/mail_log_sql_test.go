package personalnotify

import (
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestMailLogIsThePersonsOwn (R9, R11): the log lists the person's own
// mails, newest first, with the subject as sent or, for a mail not sent
// yet, rendered in the person's language; another person's mails are not
// in it.
func TestMailLogIsThePersonsOwn(t *testing.T) {
	w := newWorld(t, "log")
	sent := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{"host": "web-1", "check": "cpu"}`)
	w.exec(`UPDATE personal_notify_mails SET status = 'sent', mail_subject = 'Critical: cpu on web-1 · Org log', finished_at = now(),
		created_at = now() - interval '1 minute' WHERE id = $1`, sent)
	pending := w.queueMail(w.viewer, notifyprefs.EventRunFailed, `{"template": "deploy"}`)
	w.exec(`UPDATE users SET locale = 'de' WHERE id = $1`, w.viewer)
	w.queueMail(w.operator, notifyprefs.EventAlertCritical, `{}`)

	log := NewMailLog(NewSQLStore(w.d))
	got, err := log.Recent(bg, w.viewer)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("entries = %+v", got)
	}
	if got[0].ID != pending || got[0].Status != "pending" || got[0].Subject != "Lauf fehlgeschlagen: deploy · Org log" || got[0].OrgName != "Org log" {
		t.Fatalf("pending entry = %+v", got[0])
	}
	if got[1].ID != sent || got[1].Status != "sent" || got[1].Subject != "Critical: cpu on web-1 · Org log" || got[1].FinishedAt == nil {
		t.Fatalf("sent entry = %+v", got[1])
	}
	if time.Since(got[0].CreatedAt) > time.Minute {
		t.Fatalf("created at = %s", got[0].CreatedAt)
	}
}

// TestReaperPrunesOldMails: finished mails are kept for Retention.
func TestReaperPrunesOldMails(t *testing.T) {
	w := newWorld(t, "mailreap")
	old := w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{}`)
	w.exec(`UPDATE personal_notify_mails SET status = 'sent', created_at = now() - interval '31 days' WHERE id = $1`, old)
	w.queueMail(w.viewer, notifyprefs.EventAlertCritical, `{}`)
	if err := NewReaper(gen.New(w.d), nil, 0, nil, nil).Sweep(bg); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM personal_notify_mails`); n != 1 {
		t.Fatalf("mails left = %d, want the recent one", n)
	}
}
