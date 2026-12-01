package statuspages

import "time"

// HistoryDays is how many days a public page shows per component (spec
// "History and uptime").
const HistoryDays = 90

// DaySeconds is one component's day: the seconds it spent in each public
// state, as the roll-up counted them.
type DaySeconds struct {
	OK, Warn, Crit, NoData, Maintenance int
}

// observed is the time the component had a known state: everything but
// no data.
func (d DaySeconds) observed() int { return d.OK + d.Warn + d.Crit + d.Maintenance }

// DayColour is a day's bar (plan 5A-2 R14).
type DayColour string

const (
	DayOutage      DayColour = "outage"      // red
	DayDegraded    DayColour = "degraded"    // amber
	DayMaintenance DayColour = "maintenance" // blue
	DayOperational DayColour = "operational" // green
	DayNoData      DayColour = "no_data"     // grey
)

// dayNoise is the most outage or degraded time a day may have and still
// not turn its bar red or amber: a blip under a minute is not an incident.
const dayNoise = 60

// dayColour is the spec's bar rule for a day of length length (the part
// already passed, for today): red with over a minute of outage, else
// amber with over a minute of degraded time, else blue when the day saw
// maintenance and nothing without data, else green when it was observed
// for more than half of length, else grey.
func dayColour(d DaySeconds, length time.Duration) DayColour {
	switch {
	case d.Crit > dayNoise:
		return DayOutage
	case d.Warn > dayNoise:
		return DayDegraded
	case d.Maintenance > 0 && d.NoData == 0:
		return DayMaintenance
	case time.Duration(d.observed())*time.Second*2 > length:
		return DayOperational
	}
	return DayNoData
}

// Day is one bar of a component's history.
type Day struct {
	// Date is the day's midnight in the page's time zone.
	Date   time.Time
	Colour DayColour
	// OutageMinutes and DegradedMinutes are the tooltip's numbers,
	// rounded to the nearest minute.
	OutageMinutes, DegradedMinutes int
	// Incidents are the titles of the incidents open on this component
	// some time that day, at most three; MoreIncidents counts the rest
	// (plan 5B R11).
	Incidents     []string
	MoreIncidents int
}

// dayKey names a calendar day.
func dayKey(t time.Time) string { return t.Format(time.DateOnly) }

// midnight is the start of t's day in loc.
func midnight(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
}

// historyStart is the first day a page shows at now: HistoryDays days
// ending today, in loc.
func historyStart(now time.Time, loc *time.Location) time.Time {
	return midnight(now, loc).AddDate(0, 0, -(HistoryDays - 1))
}

// buildDays lays out the HistoryDays bars ending today in loc, oldest
// first, from the rows by day key. A day without a row has no data. A
// day is judged by the part of it the component could be observed: today
// up to now, and the day it was created (created) from its creation on
// (fix round 1, finding 3).
func buildDays(rows map[string]DaySeconds, now time.Time, loc *time.Location, created time.Time) []Day {
	out := make([]Day, HistoryDays)
	start := historyStart(now, loc)
	for i := range out {
		day := start.AddDate(0, 0, i)
		from, end := day, day.AddDate(0, 0, 1)
		if end.After(now) {
			end = now
		}
		if created.After(from) && created.Before(end) {
			from = created
		}
		length := end.Sub(from)
		d := rows[dayKey(day)]
		out[i] = Day{Date: day, Colour: dayColour(d, length), OutageMinutes: (d.Crit + 30) / 60, DegradedMinutes: (d.Warn + 30) / 60}
	}
	return out
}

// uptime is 1 − outage / (operational + degraded + outage) over the rows,
// in percent, floored to two decimals so an outage never reads 100.00
// (plan 5A-2 R15). Maintenance and no data count on neither side; known
// is false when nothing was observed.
func uptime(rows map[string]DaySeconds) (pct float64, known bool) {
	var ok, warn, crit int64
	for _, d := range rows {
		ok, warn, crit = ok+int64(d.OK), warn+int64(d.Warn), crit+int64(d.Crit)
	}
	total := ok + warn + crit
	if total == 0 {
		return 0, false
	}
	// Hundredths of a percent in integers, so the floor is exact.
	return float64((total-crit)*10000/total) / 100, true
}
