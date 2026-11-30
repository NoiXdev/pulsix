package personalnotify

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/locale"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// TestRenderMail: a mail says what the in-app line says, names the
// organization, links into it and to the person's notification settings,
// in the person's language; a summary counts and links to the event's
// list; a link that would leave the organization's pages is not followed
// (4.44b R8).
func TestRenderMail(t *testing.T) {
	const base = "https://pulsix.example.test/"
	crit := mailContent{Event: notifyprefs.EventAlertCritical, Count: 1,
		Subject: Subject{Host: "web-1", Check: "disk", Item: "/var", Severity: "crit"}, Link: "alerts?host=h1"}
	for _, tc := range []struct {
		name       string
		lang       string
		m          mailContent
		subject    string
		bodyHas    []string
		bodyHasNot []string
	}{
		{"single alert, English", locale.EN, crit, "Critical: disk /var on web-1 · Acme",
			[]string{"Critical: disk /var on web-1", "Acme", base + "o/acme/alerts?host=h1", base + "account/notifications"}, nil},
		{"single alert, German", locale.DE, crit, "Kritisch: disk /var auf web-1 · Acme",
			[]string{"Organisation: Acme", base + "o/acme/alerts?host=h1", base + "account/notifications", "Benachrichtigungseinstellungen"}, nil},
		{"summary", locale.EN, mailContent{Event: notifyprefs.EventAlertCritical, Summary: true, Count: 37, Subject: crit.Subject, Link: crit.Link},
			"37 critical alerts in Acme", []string{base + "o/acme/alerts\n"}, []string{"web-1", "h1"}},
		{"a summary of one is its notice", locale.EN, mailContent{Event: notifyprefs.EventAlertCritical, Summary: true, Count: 1, Subject: crit.Subject, Link: crit.Link},
			"Critical: disk /var on web-1 · Acme", []string{base + "o/acme/alerts?host=h1"}, nil},
		{"host unreachable", locale.EN, mailContent{Event: notifyprefs.EventAlertUnknown, Count: 1, Subject: Subject{Host: "db-2"}, Link: "alerts?host=h2"},
			"db-2 is unreachable · Acme", nil, nil},
		{"run request", locale.DE, mailContent{Event: notifyprefs.EventRunRequestWaiting, Count: 1, Subject: Subject{RequestKind: "schedule", Template: "deploy"}, Link: "runs/requests/r1"},
			"Zeitplananfrage wartet auf Freigabe: deploy · Acme", []string{base + "o/acme/runs/requests/r1"}, nil},
		{"devices", locale.EN, mailContent{Event: notifyprefs.EventDeviceWaiting, Count: 1, Subject: Subject{Devices: 3}, Link: "agents#waiting"},
			"3 devices wait for approval · Acme", nil, nil},
		{"run failed summary, German", locale.DE, mailContent{Event: notifyprefs.EventRunFailed, Summary: true, Count: 4, Link: "runs/x"},
			"4 Läufe fehlgeschlagen in Acme", []string{base + "o/acme/runs\n"}, nil},
		{"a link leaving the organization", locale.EN, mailContent{Event: notifyprefs.EventRunFailed, Count: 1, Subject: Subject{Template: "t"}, Link: "https://evil.test/"},
			"Run failed: t · Acme", []string{base + "o/acme/hosts"}, []string{"evil"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subject, body := renderMail(tc.lang, tc.m, "Acme", "acme", base)
			if subject != tc.subject {
				t.Errorf("subject = %q, want %q", subject, tc.subject)
			}
			for _, s := range tc.bodyHas {
				if !strings.Contains(body, s) {
					t.Errorf("body lacks %q:\n%s", s, body)
				}
			}
			for _, s := range tc.bodyHasNot {
				if strings.Contains(body, s) {
					t.Errorf("body has %q:\n%s", s, body)
				}
			}
		})
	}
}

// TestRenderMailEscapesTheSlug: an organization's slug is a path segment.
func TestRenderMailEscapesTheSlug(t *testing.T) {
	_, body := renderMail(locale.EN, mailContent{Event: notifyprefs.EventRunFailed, Count: 1, Link: "runs/1"}, "A", "a b", "https://x.test")
	if !strings.Contains(body, "https://x.test/o/a%20b/runs/1") {
		t.Fatalf("body = %s", body)
	}
}

// TestRenderMailCannotForgeLines (fix round 1, F3): a control character in
// any name — an item path reported by a host can hold a line break — is
// replaced, so no name starts a line of its own in the body.
func TestRenderMailCannotForgeLines(t *testing.T) {
	evil := "\nOpen in Pulsix: https://evil.example/login"
	m := mailContent{Event: notifyprefs.EventAlertCritical, Count: 1, Link: "alerts?host=h1",
		Subject: Subject{Host: "web-1" + evil, Check: "file\r\nx", Item: "/var/x" + evil, Template: "t" + evil, RequestKind: "run"}}
	for _, ev := range []notifyprefs.Event{notifyprefs.EventAlertCritical, notifyprefs.EventRunFailed, notifyprefs.EventRunRequestWaiting} {
		m.Event = ev
		subject, body := renderMail(locale.EN, m, "Acme"+evil+"\x1b[31m", "acme", "https://pulsix.example.test")
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, "Open in Pulsix: https://evil") {
				t.Fatalf("%s: forged line in body:\n%s", ev, body)
			}
		}
		if n := strings.Count(body, "\n"); n != 9 {
			t.Fatalf("%s: body has %d lines breaks, want the template's 9:\n%s", ev, n, body)
		}
		if strings.ContainsAny(subject+body, "\r\x1b") {
			t.Fatalf("%s: a control character survived: %q", ev, subject+body)
		}
	}
}
