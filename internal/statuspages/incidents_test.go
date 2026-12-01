package statuspages

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestRaise (plan 5B R10): an open incident lifts the banner to at least
// its impact and never lowers it.
func TestRaise(t *testing.T) {
	cases := []struct {
		in     State
		impact IncidentImpact
		want   State
	}{
		{StateOperational, ImpactOutage, StateOutage},
		{StateOperational, ImpactDegraded, StateDegraded},
		{StateOutage, ImpactDegraded, StateOutage},
		{StateMaintenance, ImpactDegraded, StateDegraded},
		{StateNoData, ImpactDegraded, StateDegraded},
		{StateDegraded, ImpactOutage, StateOutage},
	}
	for _, c := range cases {
		if got := raise(c.in, c.impact); got != c.want {
			t.Errorf("raise(%s, %s) = %s, want %s", c.in, c.impact, got, c.want)
		}
	}
}

// TestApplyIncidents (plan 5B R9-R12): every open impact raises the
// banner and every affected component gets the marker, also for open
// incidents the page does not list; the shown ones split into open and
// past with their updates newest first in the page's zone and their
// components in page order; measured states stay; the timeline fills
// the tooltips.
func TestApplyIncidents(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	a, b := Component{ID: uuid.New(), DisplayName: "Website"}, Component{ID: uuid.New(), DisplayName: "Mail"}
	rows := []PublicComponent{
		{Name: "Website", State: StateOperational, Days: buildDays(nil, now, berlin, now.AddDate(0, -6, 0))},
		{Name: "Mail", State: StateOperational, Days: buildDays(nil, now, berlin, now.AddDate(0, -6, 0))},
	}
	byID := map[uuid.UUID]*PublicComponent{a.ID: &rows[0], b.ID: &rows[1]}
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	resolved2 := ago(48)
	read := PageIncidents{
		Shown: []PageIncident{
			{Title: "Mail down", Status: "identified", Impact: ImpactOutage, ComponentIDs: []uuid.UUID{b.ID, a.ID}, EarlierUpdates: 4,
				Updates: []PublicUpdate{{Status: "investigating", Body: "first", At: ago(2)}, {Status: "identified", Body: "second", At: ago(1)}}},
			{Title: "Slow", Status: "monitoring", Impact: ImpactDegraded},
			{Title: "Last week", Status: "resolved", Impact: ImpactOutage, ComponentIDs: []uuid.UUID{a.ID}, ResolvedAt: &resolved2},
		},
		OpenImpacts: []IncidentImpact{ImpactDegraded, ImpactOutage},
		Affected:    []uuid.UUID{a.ID},
		Timeline: []PageIncident{
			{Title: "Mail down", ComponentIDs: []uuid.UUID{a.ID}, Spans: []IncidentSpan{{Start: ago(2)}}},
			{Title: "Last week", ComponentIDs: []uuid.UUID{a.ID}, Spans: []IncidentSpan{{Start: ago(50), End: resolved2}}},
		},
	}
	out := PublicPage{Overall: StateOperational}
	applyIncidents(&out, read, []Component{a, b}, byID, now, berlin)
	if out.Overall != StateOutage {
		t.Fatalf("banner %s", out.Overall)
	}
	if len(out.Incidents) != 2 || out.Incidents[0].Title != "Mail down" || out.Incidents[1].Title != "Slow" {
		t.Fatalf("open %+v", out.Incidents)
	}
	m := out.Incidents[0]
	if len(m.Components) != 2 || m.Components[0] != "Website" || m.Components[1] != "Mail" {
		t.Fatalf("components in page order: %v", m.Components)
	}
	if m.Updates[0].Body != "second" || m.Updates[0].At.Location() != berlin || m.EarlierUpdates != 4 {
		t.Fatalf("updates newest first in the page's zone: %+v", m.Updates)
	}
	if len(out.PastIncidents) != 1 || out.PastIncidents[0].Title != "Last week" || out.PastIncidents[0].ResolvedAt.Location() != berlin {
		t.Fatalf("past %+v", out.PastIncidents)
	}
	if !rows[0].Incident || rows[1].Incident || rows[0].State != StateOperational {
		t.Fatalf("markers follow Affected only: %+v %+v", rows[0], rows[1])
	}
	if today := rows[0].Days[HistoryDays-1]; len(today.Incidents) != 1 || today.Incidents[0] != "Mail down" {
		t.Fatalf("today on Website: %+v", today.Incidents)
	}
	if twoAgo := rows[0].Days[HistoryDays-3]; len(twoAgo.Incidents) != 1 || twoAgo.Incidents[0] != "Last week" {
		t.Fatalf("two days ago on Website: %+v", twoAgo.Incidents)
	}
	if got := rows[1].Days[HistoryDays-1].Incidents; len(got) != 0 {
		t.Fatalf("Mail has no timeline entry: %v", got)
	}

	// A degraded incident does not lower a measured outage; no open
	// incident keeps the measured banner.
	out = PublicPage{Overall: StateOutage}
	applyIncidents(&out, PageIncidents{OpenImpacts: []IncidentImpact{ImpactDegraded}}, nil, nil, now, berlin)
	if out.Overall != StateOutage {
		t.Fatalf("degraded over outage: %s", out.Overall)
	}
	out = PublicPage{Overall: StateMaintenance}
	applyIncidents(&out, PageIncidents{Shown: read.Shown[2:]}, nil, nil, now, berlin)
	if out.Overall != StateMaintenance || len(out.Incidents) != 0 {
		t.Fatalf("resolved only: %+v", out)
	}
}

// TestDayIncidentTitles (plan 5B R11): a day names each overlapping
// incident once, also with several spans, at most three, and counts the
// rest; two incidents of one title count twice (fix round 1, finding
// 8); a span ending at midnight does not reach into the next day.
func TestDayIncidentTitles(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	d1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	days := []Day{{Date: d1}, {Date: d1.AddDate(0, 0, 1)}, {Date: d1.AddDate(0, 0, 2)}}
	sp := func(n int, title string, from, to time.Time) incidentSpan {
		return incidentSpan{n, title, IncidentSpan{Start: from, End: to}}
	}
	spans := []incidentSpan{
		sp(0, "A", d1.Add(time.Hour), d1.AddDate(0, 0, 1)),
		sp(0, "A", d1.Add(2*time.Hour), d1.Add(3*time.Hour)),
		sp(1, "B", d1.Add(time.Hour), d1.Add(2*time.Hour)),
		sp(2, "C", d1.Add(time.Hour), d1.Add(2*time.Hour)),
		sp(3, "D", d1.Add(time.Hour), d1.Add(2*time.Hour)),
		sp(4, "D", d1.Add(time.Hour), d1.Add(2*time.Hour)),
		sp(5, "Open", d1.AddDate(0, 0, 2).Add(time.Hour), time.Time{}),
	}
	dayIncidents(days, spans, now)
	if got := days[0]; len(got.Incidents) != 3 || got.Incidents[0] != "A" || got.MoreIncidents != 2 {
		t.Fatalf("day 1: %+v", got)
	}
	if got := days[1]; len(got.Incidents) != 0 {
		t.Fatalf("day 2: %+v", got)
	}
	if got := days[2]; len(got.Incidents) != 1 || got.Incidents[0] != "Open" {
		t.Fatalf("day 3: %+v", got)
	}
}
