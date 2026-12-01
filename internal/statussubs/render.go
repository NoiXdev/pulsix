package statussubs

import (
	"fmt"
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/safemd"
)

// Mail texts (plan R13): plain text in the page's language, holding only
// what the page shows the public. The mails never name the technology
// behind the page.

type mailTexts struct {
	confirmSubject string // page
	confirmBody    string // page, page URL, link, hours
	incidentSubj   string // page, title, status
	maintSubj      map[string]string
	status         map[string]string
	impact         map[string]string
	statusLine     string // status, impact
	moreUpdates    string // count
	window         string // span
	inProgress     string
	viewPage       string // URL
	footer         string // page, unsubscribe URL
	months         [12]string
	dateFormat     string // day, month, year
}

var mailCatalogue = map[string]mailTexts{
	"en": {
		confirmSubject: "Confirm your subscription to %s",
		confirmBody: "Someone, hopefully you, asked to receive e-mail updates from the status page %s (%s).\n\n" +
			"To confirm, open this link within %d hours and press the button:\n%s\n\n" +
			"If you did not ask for this, ignore this e-mail. The address is deleted if it is not confirmed.",
		incidentSubj: "[%s] %s: %s",
		maintSubj: map[string]string{
			WhatAnnounced: "[%s] Scheduled maintenance: %s",
			WhatChanged:   "[%s] Maintenance changed: %s",
			WhatStarted:   "[%s] Maintenance started: %s",
		},
		status:      map[string]string{"investigating": "Investigating", "identified": "Identified", "monitoring": "Monitoring", "resolved": "Resolved"},
		impact:      map[string]string{"degraded": "Degraded performance", "outage": "Outage"},
		statusLine:  "Status: %s · Impact: %s",
		moreUpdates: "%d more updates are on the status page.",
		window:      "When: %s",
		inProgress:  "In progress now.",
		viewPage:    "Status page: %s",
		footer:      "You receive this e-mail because you subscribed to updates of %s.\nUnsubscribe: %s",
		months:      [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
		dateFormat:  "%d %s %d",
	},
	"de": {
		confirmSubject: "Bestätige dein Abonnement von %s",
		confirmBody: "Jemand, hoffentlich du, möchte E-Mail-Benachrichtigungen der Statusseite %s (%s) erhalten.\n\n" +
			"Zum Bestätigen öffne diesen Link innerhalb von %d Stunden und drücke die Schaltfläche:\n%s\n\n" +
			"Wenn du das nicht angefordert hast, ignoriere diese E-Mail. Die Adresse wird gelöscht, wenn sie nicht bestätigt wird.",
		incidentSubj: "[%s] %s: %s",
		maintSubj: map[string]string{
			WhatAnnounced: "[%s] Geplante Wartung: %s",
			WhatChanged:   "[%s] Wartung geändert: %s",
			WhatStarted:   "[%s] Wartung begonnen: %s",
		},
		status:      map[string]string{"investigating": "Wird untersucht", "identified": "Ursache gefunden", "monitoring": "Wird beobachtet", "resolved": "Behoben"},
		impact:      map[string]string{"degraded": "Eingeschränkte Leistung", "outage": "Ausfall"},
		statusLine:  "Status: %s · Auswirkung: %s",
		moreUpdates: "%d weitere Meldungen stehen auf der Statusseite.",
		window:      "Wann: %s",
		inProgress:  "Läuft gerade.",
		viewPage:    "Statusseite: %s",
		footer:      "Du erhältst diese E-Mail, weil du Benachrichtigungen von %s abonniert hast.\nAbbestellen: %s",
		months:      [12]string{"Jan.", "Feb.", "März", "Apr.", "Mai", "Juni", "Juli", "Aug.", "Sept.", "Okt.", "Nov.", "Dez."},
		dateFormat:  "%d. %s %d",
	},
}

func textsFor(lang string) mailTexts {
	if t, ok := mailCatalogue[lang]; ok {
		return t
	}
	return mailCatalogue["en"]
}

// moment writes an instant in loc: "1 Dec 2026, 14:05 CET".
func (t mailTexts) moment(at time.Time, loc *time.Location) string {
	at = at.In(loc)
	return fmt.Sprintf(t.dateFormat, at.Day(), t.months[at.Month()-1], at.Year()) + ", " + at.Format("15:04 MST")
}

// mailPage is what every mail says about its page.
type mailPage struct {
	Name, URL string
	Language  string
	Location  *time.Location
}

// mailUpdate is one incident update in a mail.
type mailUpdate struct {
	Status, Body string
	At           time.Time
}

// mailIncident is an incident as a mail tells it.
type mailIncident struct {
	Title, Status, Impact string
	// Updates are the burst's, newest first; More counts those left out.
	Updates []mailUpdate
	More    int
}

func renderConfirm(p mailPage, link string) (subject, body string) {
	t := textsFor(p.Language)
	return fmt.Sprintf(t.confirmSubject, p.Name), fmt.Sprintf(t.confirmBody, p.Name, p.URL, int(ConfirmValidity/time.Hour), link)
}

func renderIncident(p mailPage, inc mailIncident, unsubscribe string) (subject, body string) {
	t := textsFor(p.Language)
	var b strings.Builder
	b.WriteString(inc.Title + "\n" + fmt.Sprintf(t.statusLine, t.status[inc.Status], t.impact[inc.Impact]) + "\n")
	for _, u := range inc.Updates {
		b.WriteString("\n" + t.moment(u.At, p.Location) + " · " + t.status[u.Status] + "\n")
		if text := safemd.Plain(u.Body); text != "" {
			b.WriteString(text + "\n")
		}
	}
	if inc.More > 0 {
		b.WriteString("\n" + fmt.Sprintf(t.moreUpdates, inc.More) + "\n")
	}
	return fmt.Sprintf(t.incidentSubj, p.Name, inc.Title, t.status[inc.Status]), b.String() + tail(t, p, unsubscribe)
}

// mailAnnouncement is an announced stretch as a mail tells it.
type mailAnnouncement struct {
	Title, Text string
	Start, End  time.Time
	Active      bool
}

func renderMaintenance(p mailPage, what string, a mailAnnouncement, unsubscribe string) (subject, body string) {
	t := textsFor(p.Language)
	var b strings.Builder
	b.WriteString(a.Title + "\n" + fmt.Sprintf(t.window, t.moment(a.Start, p.Location)+" – "+t.moment(a.End, p.Location)) + "\n")
	if a.Active {
		b.WriteString(t.inProgress + "\n")
	}
	if text := strings.TrimSpace(a.Text); text != "" {
		b.WriteString("\n" + text + "\n")
	}
	subj, ok := t.maintSubj[what]
	if !ok {
		subj = t.maintSubj[WhatAnnounced]
	}
	return fmt.Sprintf(subj, p.Name, a.Title), b.String() + tail(t, p, unsubscribe)
}

// tail is the page link and the unsubscribe footer of an event mail.
func tail(t mailTexts, p mailPage, unsubscribe string) string {
	return "\n" + fmt.Sprintf(t.viewPage, p.URL) + "\n\n-- \n" + fmt.Sprintf(t.footer, p.Name, unsubscribe) + "\n"
}
