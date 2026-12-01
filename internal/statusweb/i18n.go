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
	Banner         map[statuspages.State]string
	State          map[statuspages.State]string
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
	Impact           map[statuspages.IncidentImpact]string
	IncidentStatus   map[string]string
	months           [12]string
	decimal          string
}

var catalogue = map[string]texts{
	"en": {
		Lang:          "en",
		NotFoundTitle: "Page not found",
		NotFoundBody:  "There is no status page at this address.",
		TooManyTitle:  "Too many requests",
		TooManyBody:   "Please wait a minute and try again.",
		Banner: map[statuspages.State]string{
			statuspages.StateOperational: "All systems operational", statuspages.StateDegraded: "Degraded performance",
			statuspages.StateOutage: "Outage", statuspages.StateMaintenance: "Under maintenance", statuspages.StateNoData: "No data",
		},
		State: map[statuspages.State]string{
			statuspages.StateOperational: "Operational", statuspages.StateDegraded: "Degraded performance",
			statuspages.StateOutage: "Outage", statuspages.StateMaintenance: "Under maintenance", statuspages.StateNoData: "No data",
		},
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
		Impact:             map[statuspages.IncidentImpact]string{statuspages.ImpactDegraded: "Degraded performance", statuspages.ImpactOutage: "Outage"},
		IncidentStatus: map[string]string{
			"investigating": "Investigating", "identified": "Identified", "monitoring": "Monitoring", "resolved": "Resolved",
		},
		months:  [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
		decimal: ".",
	},
	"de": {
		Lang:          "de",
		NotFoundTitle: "Seite nicht gefunden",
		NotFoundBody:  "Unter dieser Adresse gibt es keine Statusseite.",
		TooManyTitle:  "Zu viele Anfragen",
		TooManyBody:   "Bitte warte eine Minute und versuche es dann erneut.",
		Banner: map[statuspages.State]string{
			statuspages.StateOperational: "Alle Systeme in Betrieb", statuspages.StateDegraded: "Eingeschränkte Leistung",
			statuspages.StateOutage: "Ausfall", statuspages.StateMaintenance: "In Wartung", statuspages.StateNoData: "Keine Daten",
		},
		State: map[statuspages.State]string{
			statuspages.StateOperational: "In Betrieb", statuspages.StateDegraded: "Eingeschränkte Leistung",
			statuspages.StateOutage: "Ausfall", statuspages.StateMaintenance: "In Wartung", statuspages.StateNoData: "Keine Daten",
		},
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
		Impact:             map[statuspages.IncidentImpact]string{statuspages.ImpactDegraded: "Eingeschränkte Leistung", statuspages.ImpactOutage: "Ausfall"},
		IncidentStatus: map[string]string{
			"investigating": "Wird untersucht", "identified": "Ursache gefunden", "monitoring": "Wird beobachtet", "resolved": "Behoben",
		},
		months:  [12]string{"Jan.", "Feb.", "März", "Apr.", "Mai", "Juni", "Juli", "Aug.", "Sept.", "Okt.", "Nov.", "Dez."},
		decimal: ",",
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
