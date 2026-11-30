package personalnotify

import (
	"strings"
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

// TestMailLogHidesWhatThePersonMayNoLongerSee (fix round 1, F1): the log
// lists only the events the person's current role or extras allow in
// each organization, as the bell does (4.44a R11), and a skipped mail
// never shows what it was about.
func TestMailLogHidesWhatThePersonMayNoLongerSee(t *testing.T) {
	w := newWorld(t, "demoted")
	sent := w.queueMail(w.operator, notifyprefs.EventRunRequestWaiting, `{"request_kind": "schedule", "template": "deploy-prod"}`)
	w.exec(`UPDATE personal_notify_mails SET status = 'sent', mail_subject = 'Schedule request waits for approval: deploy-prod · Org demoted' WHERE id = $1`, sent)
	w.queueMail(w.operator, notifyprefs.EventRunRequestWaiting, `{"request_kind": "run", "template": "deploy-prod"}`)
	skipped := w.queueMail(w.operator, notifyprefs.EventAlertCritical, `{"host": "secret-host"}`)
	w.exec(`UPDATE personal_notify_mails SET status = 'skipped' WHERE id = $1`, skipped)
	log := NewMailLog(NewSQLStore(w.d))

	got, err := log.Recent(bg, w.operator)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("operator's log = %+v", got)
	}
	for _, e := range got {
		if e.ID == skipped && e.Subject != "" {
			t.Fatalf("skipped mail shows %q", e.Subject)
		}
	}

	w.exec(`UPDATE org_memberships SET role = 'viewer' WHERE org_id = $1 AND user_id = $2`, w.org, w.operator)
	got, err = log.Recent(bg, w.operator)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != skipped || got[0].Subject != "" {
		t.Fatalf("after the demotion: %+v, want only the skipped alert mail without a subject", got)
	}
	for _, e := range got {
		if strings.Contains(e.Subject, "deploy-prod") {
			t.Fatalf("a request the viewer may not see is in the log: %+v", e)
		}
	}
}
