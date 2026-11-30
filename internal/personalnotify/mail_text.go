package personalnotify

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/noixdev/pulsix/internal/locale"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// mailContent is what a mail is about: a notice, or a summary of Count
// notices of one event (a summary of one is sent as its notice).
type mailContent struct {
	Event   notifyprefs.Event
	Summary bool
	Count   int
	Subject Subject
	Link    string
}

// mailTexts are a language's lines; they mirror the SPA's in-app lines
// (web/src/i18n/*/inbox.ts) so a mail says what the bell says.
type mailTexts struct {
	critical, warning, unknownCheck, unknownHost, resolvedCheck, resolvedHost string
	request, requestBare, devicesOne, devicesMany, runFailed, runFailedBare   string
	requestKinds                                                              map[string]string
	summaries                                                                 map[notifyprefs.Event]string
	single, summary, org, open, footer                                        string
	// on joins a check and its host ("cpu on web-1").
	on string
}

var mailCatalogue = map[string]mailTexts{
	locale.EN: {
		critical: "Critical: %s", warning: "Warning: %s",
		unknownCheck: "Unreachable or unknown: %s", unknownHost: "%s is unreachable",
		resolvedCheck: "Resolved: %s", resolvedHost: "Resolved: %s",
		request: "%s waits for approval: %s", requestBare: "%s waits for approval",
		devicesOne: "1 device waits for approval", devicesMany: "%d devices wait for approval",
		runFailed: "Run failed: %s", runFailedBare: "A run failed",
		requestKinds: map[string]string{"run": "Run request", "retry_failed": "Retry request", "schedule": "Schedule request",
			"trigger": "Webhook trigger request", "schedule_review": "Schedule review", "trigger_review": "Trigger review", "": "Request"},
		summaries: map[notifyprefs.Event]string{
			notifyprefs.EventAlertCritical: "%d critical alerts", notifyprefs.EventAlertWarning: "%d warnings",
			notifyprefs.EventAlertUnknown: "%d hosts or agents unreachable", notifyprefs.EventAlertResolved: "%d alerts resolved",
			notifyprefs.EventRunRequestWaiting: "%d run requests wait for approval", notifyprefs.EventRunFailed: "%d runs failed",
			notifyprefs.EventDeviceWaiting: "%d device notices",
		},
		single: "%s · %s", summary: "%s in %s", org: "Organization: %s", open: "Open in Pulsix:", on: " on ",
		footer: "You get this e-mail because you turned it on in your notification settings. Change what reaches you:",
	},
	locale.DE: {
		critical: "Kritisch: %s", warning: "Warnung: %s",
		unknownCheck: "Nicht erreichbar oder unbekannt: %s", unknownHost: "%s ist nicht erreichbar",
		resolvedCheck: "Behoben: %s", resolvedHost: "Behoben: %s",
		request: "%s wartet auf Freigabe: %s", requestBare: "%s wartet auf Freigabe",
		devicesOne: "1 Gerät wartet auf Freigabe", devicesMany: "%d Geräte warten auf Freigabe",
		runFailed: "Lauf fehlgeschlagen: %s", runFailedBare: "Ein Lauf ist fehlgeschlagen",
		requestKinds: map[string]string{"run": "Laufanfrage", "retry_failed": "Wiederholungsanfrage", "schedule": "Zeitplananfrage",
			"trigger": "Webhook-Trigger-Anfrage", "schedule_review": "Zeitplan-Prüfung", "trigger_review": "Trigger-Prüfung", "": "Anfrage"},
		summaries: map[notifyprefs.Event]string{
			notifyprefs.EventAlertCritical: "%d kritische Alarme", notifyprefs.EventAlertWarning: "%d Warnungen",
			notifyprefs.EventAlertUnknown: "%d Hosts oder Agents nicht erreichbar", notifyprefs.EventAlertResolved: "%d Alarme behoben",
			notifyprefs.EventRunRequestWaiting: "%d Laufanfragen warten auf Freigabe", notifyprefs.EventRunFailed: "%d Läufe fehlgeschlagen",
			notifyprefs.EventDeviceWaiting: "%d Gerätemeldungen",
		},
		single: "%s · %s", summary: "%s in %s", org: "Organisation: %s", open: "In Pulsix öffnen:", on: " auf ",
		footer: "Sie erhalten diese E-Mail, weil Sie sie in Ihren Benachrichtigungseinstellungen eingeschaltet haben. Ändern, was Sie erreicht:",
	},
}

// summaryLinks is where a summary opens: the event's list.
var summaryLinks = map[notifyprefs.Event]string{
	notifyprefs.EventAlertCritical: "alerts", notifyprefs.EventAlertWarning: "alerts", notifyprefs.EventAlertUnknown: "alerts",
	notifyprefs.EventAlertResolved: "alerts", notifyprefs.EventRunRequestWaiting: "runs/requests",
	notifyprefs.EventRunFailed: "runs", notifyprefs.EventDeviceWaiting: "agents#waiting",
}

// renderMail writes m for an organization (its name and slug) in lang:
// the subject and a plain-text body with the line, the organization, a
// link into it and the footer link to the person's notification settings
// (4.44b R8). It names only what an in-app item names (4.44a R18): never
// a value, a detail, a reason, output or a secret.
func renderMail(lang string, m mailContent, orgName, orgSlug, publicURL string) (subject, body string) {
	m.Subject, orgName = cleanSubject(m.Subject), cleanName(orgName)
	tx, ok := mailCatalogue[lang]
	if !ok {
		tx = mailCatalogue[locale.EN]
	}
	line, link := mailLine(tx, m), m.Link
	if m.Count > 1 {
		line, link = fmt.Sprintf(tx.summaries[m.Event], m.Count), summaryLinks[m.Event]
		subject = fmt.Sprintf(tx.summary, line, orgName)
	} else {
		subject = fmt.Sprintf(tx.single, line, orgName)
	}
	base := strings.TrimRight(publicURL, "/")
	var b strings.Builder
	b.WriteString(line + "\n")
	b.WriteString(fmt.Sprintf(tx.org, orgName) + "\n\n")
	b.WriteString(tx.open + "\n" + orgHref(base, orgSlug, link) + "\n\n")
	b.WriteString("-- \n" + tx.footer + "\n" + base + "/account/notifications\n")
	return subject, b.String()
}

// cleanName replaces every control character in a name with a space, so
// no name — an item path or a unit name a host reported can hold a line
// break — starts a line of its own in the plain-text body (fix round 1,
// F3). The subject is folded by the transport as well.
func cleanName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// cleanSubject is s with every name cleaned.
func cleanSubject(s Subject) Subject {
	s.Host, s.Check, s.Item, s.Severity = cleanName(s.Host), cleanName(s.Check), cleanName(s.Item), cleanName(s.Severity)
	s.RequestKind, s.Template = cleanName(s.RequestKind), cleanName(s.Template)
	return s
}

// mailLine is a single notice's line, as the bell's item text.
func mailLine(tx mailTexts, m mailContent) string {
	s := m.Subject
	check := s.Check
	if check != "" && s.Item != "" {
		check += " " + s.Item
	}
	on := s.Host
	if check != "" {
		on = check
		if s.Host != "" {
			on = check + tx.on + s.Host
		}
	}
	switch m.Event {
	case notifyprefs.EventAlertCritical:
		return fmt.Sprintf(tx.critical, on)
	case notifyprefs.EventAlertWarning:
		return fmt.Sprintf(tx.warning, on)
	case notifyprefs.EventAlertUnknown:
		if check == "" {
			return fmt.Sprintf(tx.unknownHost, s.Host)
		}
		return fmt.Sprintf(tx.unknownCheck, on)
	case notifyprefs.EventAlertResolved:
		if check == "" {
			return fmt.Sprintf(tx.resolvedHost, s.Host)
		}
		return fmt.Sprintf(tx.resolvedCheck, on)
	case notifyprefs.EventRunRequestWaiting:
		kind, ok := tx.requestKinds[s.RequestKind]
		if !ok {
			kind = tx.requestKinds[""]
		}
		if s.Template == "" {
			return fmt.Sprintf(tx.requestBare, kind)
		}
		return fmt.Sprintf(tx.request, kind, s.Template)
	case notifyprefs.EventDeviceWaiting:
		if s.Devices <= 1 {
			return tx.devicesOne
		}
		return fmt.Sprintf(tx.devicesMany, s.Devices)
	case notifyprefs.EventRunFailed:
		if s.Template == "" {
			return tx.runFailedBare
		}
		return fmt.Sprintf(tx.runFailed, s.Template)
	}
	return string(m.Event)
}

// orgHref is link under the organization's pages, as the SPA's itemHref:
// a link that would leave them opens the organization's hosts instead.
func orgHref(base, slug, link string) string {
	prefix := base + "/o/" + url.PathEscape(slug)
	if link == "" || strings.HasPrefix(link, "/") || strings.Contains(link, "://") || strings.HasPrefix(link, "..") ||
		strings.ContainsAny(link, "\r\n\\") {
		return prefix + "/hosts"
	}
	return prefix + "/" + link
}
