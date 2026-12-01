package statusweb

import (
	"fmt"
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// texts are a page's strings in one language (plan 5A-2 R10). The public
// page never names the technology behind it.
type texts struct {
	Lang           string
	NotFoundTitle  string
	NotFoundBody   string
	TooManyTitle   string
	TooManyBody    string
	DaysAgo        string
	Today          string
	Uptime         string // "%s uptime"
	UptimeUnknown  string // shown: "—" (spec "History and uptime")
	UptimeUnread   string // read out by a screen reader instead of the dash
	HistoryLabel   string // "%s: 90 days of history, %s"
	NoData         string
	OutageMinutes  string // "Outage %d min"
	DegradedMinute string // "Degraded %d min"
	Operational    string
	Maintenance    string
	PoweredBy      string
	// Scheduled maintenance (plan 5A-3 R10).
	MaintenanceHeading string
	InProgress         string
	Scheduled          string
	// Incidents (plan 5B R12).
	IncidentsHeading string
	PastHeading      string
	IncidentMarker   string
	Affected         string // "Affected: %s"
	ResolvedAt       string // "Resolved %s"
	DayIncidents     string // "Incident: %s"
	DayMore          string // "+%d more"
	EarlierOne       string // "1 earlier update"
	EarlierMany      string // "%d earlier updates"
	IncidentStatus   map[string]string
	// Subscriptions (plan 5C-3).
	SubscribeHeading  string
	SubscribeText     string
	EmailPlaceholder  string
	SubscribeButton   string
	Privacy           string
	BackToPage        string
	CheckInboxTitle   string
	CheckInboxBody    string
	BadAddressTitle   string
	BadAddressBody    string
	ConfirmTitle      string
	ConfirmBody       string
	ConfirmButton     string
	ConfirmedTitle    string
	ConfirmedBody     string // page name
	StaleTitle        string
	StaleBody         string
	UnsubscribeTitle  string
	UnsubscribeBody   string
	UnsubscribeButton string
	UnsubscribedTitle string
	UnsubscribedBody  string
	months            [12]string
	decimal           string
}

var catalogue = map[string]texts{
	"en": {
		Lang:               "en",
		NotFoundTitle:      "Page not found",
		NotFoundBody:       "There is no status page at this address.",
		TooManyTitle:       "Too many requests",
		TooManyBody:        "Please wait a minute and try again.",
		DaysAgo:            "90 days ago",
		Today:              "Today",
		Uptime:             "%s uptime",
		UptimeUnknown:      "—",
		UptimeUnread:       "no uptime yet",
		HistoryLabel:       "%s: the last 90 days, %s",
		NoData:             "No data",
		OutageMinutes:      "Outage %d min",
		DegradedMinute:     "Degraded %d min",
		Operational:        "Operational",
		Maintenance:        "Maintenance",
		PoweredBy:          "Powered by Pulsix",
		MaintenanceHeading: "Scheduled maintenance",
		InProgress:         "In progress",
		Scheduled:          "Scheduled",
		IncidentsHeading:   "Incidents",
		PastHeading:        "Past incidents",
		IncidentMarker:     "Incident",
		Affected:           "Affected: %s",
		ResolvedAt:         "Resolved %s",
		DayIncidents:       "Incident: %s",
		DayMore:            "+%d more",
		EarlierOne:         "1 earlier update",
		EarlierMany:        "%d earlier updates",
		IncidentStatus: map[string]string{
			"investigating": "Investigating", "identified": "Identified", "monitoring": "Monitoring", "resolved": "Resolved",
		},
		SubscribeHeading:  "Get updates by e-mail",
		SubscribeText:     "We e-mail you when an incident is opened, updated or resolved and when maintenance is announced or starts.",
		EmailPlaceholder:  "you@example.com",
		SubscribeButton:   "Subscribe",
		Privacy:           "Privacy",
		BackToPage:        "Back to the status page",
		CheckInboxTitle:   "Check your inbox",
		CheckInboxBody:    "If the address can receive e-mail from this page, a message with a confirmation link is on its way. The link works for 48 hours.",
		BadAddressTitle:   "Please check the address",
		BadAddressBody:    "That is not an e-mail address we can send to. Go back and enter it again.",
		ConfirmTitle:      "Confirm your subscription",
		ConfirmBody:       "Press the button to receive e-mail updates from this status page.",
		ConfirmButton:     "Confirm subscription",
		ConfirmedTitle:    "Subscription confirmed",
		ConfirmedBody:     "You will receive e-mail updates from %s. Every e-mail has a link to unsubscribe.",
		StaleTitle:        "This link is no longer valid",
		StaleBody:         "It was used already or is older than 48 hours. Subscribe again on the status page.",
		UnsubscribeTitle:  "Unsubscribe",
		UnsubscribeBody:   "Press the button to stop receiving e-mail from this status page.",
		UnsubscribeButton: "Unsubscribe",
		UnsubscribedTitle: "You are unsubscribed",
		UnsubscribedBody:  "You will receive no more e-mail from this status page.",
		months:            [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
		decimal:           ".",
	},
	"de": {
		Lang:               "de",
		NotFoundTitle:      "Seite nicht gefunden",
		NotFoundBody:       "Unter dieser Adresse gibt es keine Statusseite.",
		TooManyTitle:       "Zu viele Anfragen",
		TooManyBody:        "Bitte warte eine Minute und versuche es dann erneut.",
		DaysAgo:            "vor 90 Tagen",
		Today:              "Heute",
		Uptime:             "%s Verfügbarkeit",
		UptimeUnknown:      "—",
		UptimeUnread:       "noch keine Verfügbarkeit",
		HistoryLabel:       "%s: die letzten 90 Tage, %s",
		NoData:             "Keine Daten",
		OutageMinutes:      "Ausfall %d Min.",
		DegradedMinute:     "Eingeschränkt %d Min.",
		Operational:        "In Betrieb",
		Maintenance:        "Wartung",
		PoweredBy:          "Powered by Pulsix",
		MaintenanceHeading: "Geplante Wartungen",
		InProgress:         "Läuft",
		Scheduled:          "Geplant",
		IncidentsHeading:   "Vorfälle",
		PastHeading:        "Vergangene Vorfälle",
		IncidentMarker:     "Vorfall",
		Affected:           "Betroffen: %s",
		ResolvedAt:         "Behoben %s",
		DayIncidents:       "Vorfall: %s",
		DayMore:            "+%d weitere",
		EarlierOne:         "1 frühere Meldung",
		EarlierMany:        "%d frühere Meldungen",
		IncidentStatus: map[string]string{
			"investigating": "Wird untersucht", "identified": "Ursache gefunden", "monitoring": "Wird beobachtet", "resolved": "Behoben",
		},
		SubscribeHeading:  "Benachrichtigungen per E-Mail",
		SubscribeText:     "Wir schreiben dir, wenn ein Vorfall eröffnet, aktualisiert oder behoben wird und wenn eine Wartung angekündigt wird oder beginnt.",
		EmailPlaceholder:  "du@example.com",
		SubscribeButton:   "Abonnieren",
		Privacy:           "Datenschutz",
		BackToPage:        "Zurück zur Statusseite",
		CheckInboxTitle:   "Schau in dein Postfach",
		CheckInboxBody:    "Wenn die Adresse E-Mails dieser Seite empfangen kann, ist eine Nachricht mit einem Bestätigungslink unterwegs. Der Link gilt 48 Stunden.",
		BadAddressTitle:   "Bitte prüfe die Adresse",
		BadAddressBody:    "An diese E-Mail-Adresse können wir nicht schreiben. Geh zurück und gib sie noch einmal ein.",
		ConfirmTitle:      "Abonnement bestätigen",
		ConfirmBody:       "Drücke die Schaltfläche, um E-Mail-Benachrichtigungen dieser Statusseite zu erhalten.",
		ConfirmButton:     "Abonnement bestätigen",
		ConfirmedTitle:    "Abonnement bestätigt",
		ConfirmedBody:     "Du erhältst E-Mail-Benachrichtigungen von %s. Jede E-Mail enthält einen Link zum Abbestellen.",
		StaleTitle:        "Dieser Link gilt nicht mehr",
		StaleBody:         "Er wurde schon benutzt oder ist älter als 48 Stunden. Abonniere auf der Statusseite neu.",
		UnsubscribeTitle:  "Abbestellen",
		UnsubscribeBody:   "Drücke die Schaltfläche, um keine E-Mails dieser Statusseite mehr zu erhalten.",
		UnsubscribeButton: "Abbestellen",
		UnsubscribedTitle: "Du hast abbestellt",
		UnsubscribedBody:  "Du erhältst keine E-Mails dieser Statusseite mehr.",
		months:            [12]string{"Jan.", "Feb.", "März", "Apr.", "Mai", "Juni", "Juli", "Aug.", "Sept.", "Okt.", "Nov.", "Dez."},
		decimal:           ",",
	},
}

// date writes a day the language's way: "1 Dec 2026", "1. Dez. 2026".
func (t texts) date(d time.Time) string {
	if t.Lang == "de" {
		return fmt.Sprintf("%d. %s %d", d.Day(), t.months[d.Month()-1], d.Year())
	}
	return fmt.Sprintf("%d %s %d", d.Day(), t.months[d.Month()-1], d.Year())
}

// percent writes an uptime with two decimals and the language's decimal
// mark: "99.95 %", "99,95 %".
func (t texts) percent(v float64) string {
	return strings.Replace(fmt.Sprintf("%.2f", v), ".", t.decimal, 1) + " %"
}

// tooltip is a bar's title: the date, then what the day held, then the
// incidents open on the component that day (plan 5B R11).
func (t texts) tooltip(d statuspages.Day) string {
	s := t.date(d.Date) + " · "
	switch d.Colour {
	case statuspages.DayNoData:
		s += t.NoData
	case statuspages.DayMaintenance:
		s += t.Maintenance
		if d.OutageMinutes > 0 || d.DegradedMinutes > 0 {
			s += " · " + fmt.Sprintf(t.OutageMinutes, d.OutageMinutes) + " · " + fmt.Sprintf(t.DegradedMinute, d.DegradedMinutes)
		}
	default:
		s += fmt.Sprintf(t.OutageMinutes, d.OutageMinutes) + " · " + fmt.Sprintf(t.DegradedMinute, d.DegradedMinutes)
	}
	if len(d.Incidents) > 0 {
		names := strings.Join(d.Incidents, ", ")
		if d.MoreIncidents > 0 {
			names += " " + fmt.Sprintf(t.DayMore, d.MoreIncidents)
		}
		s += " · " + fmt.Sprintf(t.DayIncidents, names)
	}
	return s
}

// moment writes an instant, already in the page's time zone: "1 Dec
// 2026, 14:05 CET".
func (t texts) moment(at time.Time) string {
	return t.date(at) + ", " + at.Format("15:04 MST")
}

// span writes a maintenance stretch, already in the page's time zone: the
// date once when it starts and ends on one day, both dates otherwise; the
// zone's abbreviation after the end, or after each time when a DST change
// lies between ("5 Dec 2026, 02:00 – 04:00 CET").
func (t texts) span(start, end time.Time) string {
	from := t.date(start) + ", " + start.Format("15:04")
	sz, ez := start.Format("MST"), end.Format("MST")
	if sz != ez {
		from += " " + sz
	}
	to := end.Format("15:04") + " " + ez
	if start.Year() != end.Year() || start.YearDay() != end.YearDay() {
		to = t.date(end) + ", " + to
	}
	return from + " – " + to
}
