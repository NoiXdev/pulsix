package statussubs

import (
	"strings"
	"testing"
	"time"
)

// TestRenderMails (plan R13): plain text in the page's language with the
// page's name and address, times in its zone, Markdown as plain text, the
// unsubscribe link in the footer of event mails.
func TestRenderMails(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	en := mailPage{Name: "Acme", URL: "https://status.example.test/status/acme", Language: "en", Location: berlin}
	de := en
	de.Language = "de"
	at := time.Date(2026, 12, 1, 13, 5, 0, 0, time.UTC)

	subj, body := renderConfirm(en, "https://status.example.test/status/acme/confirm?t=TOKEN")
	if subj != "Confirm your subscription to Acme" || !strings.Contains(body, "/confirm?t=TOKEN") || !strings.Contains(body, "48 hours") {
		t.Errorf("confirm = %q\n%s", subj, body)
	}
	if subj, _ := renderConfirm(de, "x"); subj != "Bestätige dein Abonnement von Acme" {
		t.Errorf("confirm de = %q", subj)
	}

	inc := mailIncident{Title: "Website slow", Status: "monitoring", Impact: "degraded", More: 2, Updates: []mailUpdate{
		{Status: "monitoring", Body: "A fix is **out**.", At: at.Add(time.Minute)},
		{Status: "investigating", Body: "See [details](https://x.example/d).", At: at},
	}}
	subj, body = renderIncident(en, inc, "https://u.example/unsubscribe?t=U")
	for _, want := range []string{
		"Website slow\nStatus: Monitoring · Impact: Degraded performance\n",
		"1 Dec 2026, 14:06 CET · Monitoring\nA fix is out.\n",
		"1 Dec 2026, 14:05 CET · Investigating\nSee details (https://x.example/d).\n",
		"2 more updates are on the status page.",
		"Status page: https://status.example.test/status/acme",
		"Unsubscribe: https://u.example/unsubscribe?t=U",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("incident body lacks %q:\n%s", want, body)
		}
	}
	if subj != "[Acme] Website slow: Monitoring" {
		t.Errorf("incident subject = %q", subj)
	}
	if subj, body := renderIncident(de, inc, "u"); subj != "[Acme] Website slow: Wird beobachtet" || !strings.Contains(body, "1. Dez. 2026, 14:06 CET") {
		t.Errorf("incident de = %q\n%s", subj, body)
	}

	a := mailAnnouncement{Title: "DB upgrade", Text: "Short breaks.", Start: at, End: at.Add(time.Hour), Active: true}
	subj, body = renderMaintenance(en, WhatStarted, a, "u")
	if subj != "[Acme] Maintenance started: DB upgrade" || !strings.Contains(body, "When: 1 Dec 2026, 14:05 CET – 1 Dec 2026, 15:05 CET") ||
		!strings.Contains(body, "In progress now.") || !strings.Contains(body, "Short breaks.") {
		t.Errorf("maintenance = %q\n%s", subj, body)
	}
	if subj, _ := renderMaintenance(de, WhatAnnounced, a, "u"); subj != "[Acme] Geplante Wartung: DB upgrade" {
		t.Errorf("maintenance de = %q", subj)
	}
}
