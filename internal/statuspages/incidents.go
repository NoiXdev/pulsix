package statuspages

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
)

// maxDayIncidents is how many titles a day's tooltip names.
const maxDayIncidents = 3

// IncidentImpact is what an incident's author states it does.
type IncidentImpact string

const (
	ImpactDegraded IncidentImpact = "degraded"
	ImpactOutage   IncidentImpact = "outage"
)

// IncidentResolved is the status of a resolved incident; the others are
// investigating, identified and monitoring.
const IncidentResolved = "resolved"

// Incidents lists what a page says about incidents (plan 5B R9);
// internal/app adapts internal/incidents to it. Called scoped to the
// page's organization.
type Incidents interface {
	// PageIncidents reads the page's incidents for the history since
	// since, within the incidents package's bounds (fix round 1, finding
	// 2).
	PageIncidents(ctx context.Context, orgID, pageID uuid.UUID, since time.Time) (PageIncidents, error)
}

// PageIncidents is what a page knows about incidents. Shown are the open
// incidents it lists, newest first, then the past ones, last resolved
// first, with their updates oldest first; OpenImpacts and Affected cover
// every open incident on the page (the banner and the markers);
// Timeline holds the incidents the bars' tooltips name, with their
// affected component ids and open spans only.
type PageIncidents struct {
	Shown       []PageIncident
	OpenImpacts []IncidentImpact
	Affected    []uuid.UUID
	Timeline    []PageIncident
}

// PageIncident is an incident as the page reads it: nothing but what its
// author wrote, the affected components (this page's) and its times.
type PageIncident struct {
	Title        string
	Status       string
	Impact       IncidentImpact
	ComponentIDs []uuid.UUID
	// Updates are oldest first: the newest ten at most (ruling R29).
	Updates []PublicUpdate
	// EarlierUpdates counts the older updates left out.
	EarlierUpdates int
	// Spans are when it was open; a zero End is still open.
	Spans      []IncidentSpan
	ResolvedAt *time.Time
}

// IncidentSpan is a stretch an incident was open.
type IncidentSpan struct{ Start, End time.Time }

// PublicIncident is one incident on a public page.
type PublicIncident struct {
	Title  string
	Status string
	Impact IncidentImpact
	// Components are the affected components' display names, in page
	// order.
	Components []string
	// Updates are newest first, their times in the page's time zone.
	Updates []PublicUpdate
	// EarlierUpdates counts the older updates the page leaves out
	// (ruling R29).
	EarlierUpdates int
	// ResolvedAt is zero for an open incident.
	ResolvedAt time.Time
}

// PublicUpdate is one update: its status, its Markdown body (rendered by
// the page) and its time.
type PublicUpdate struct {
	Status string
	Body   string
	At     time.Time
}

// WithIncidents wires the incidents of the public pages (plan 5B).
func WithIncidents(i Incidents) Option { return func(s *Service) { s.incidents = i } }

// raise is the banner rule (plan 5B R10): an open incident lifts the
// measured overall state to at least its impact.
func raise(overall State, impact IncidentImpact) State {
	switch {
	case impact == ImpactOutage:
		return StateOutage
	case impact == ImpactDegraded && overall != StateOutage:
		return StateDegraded
	}
	return overall
}

// applyIncidents adds the incidents to the page: the open and past lists,
// the banner, the markers and the days' incident titles. comps are the
// page's components in page order, pcs their public rows by id.
func applyIncidents(out *PublicPage, read PageIncidents, comps []Component, pcs map[uuid.UUID]*PublicComponent, now time.Time, loc *time.Location) {
	names := make(map[uuid.UUID]string, len(comps))
	order := make(map[uuid.UUID]int, len(comps))
	for i, c := range comps {
		names[c.ID], order[c.ID] = c.DisplayName, i
	}
	for _, impact := range read.OpenImpacts {
		out.Overall = raise(out.Overall, impact)
	}
	for _, id := range read.Affected {
		if pc := pcs[id]; pc != nil {
			pc.Incident = true
		}
	}
	for _, inc := range read.Shown {
		ids := slices.Clone(inc.ComponentIDs)
		slices.SortStableFunc(ids, func(a, b uuid.UUID) int { return order[a] - order[b] })
		pub := PublicIncident{Title: inc.Title, Status: inc.Status, Impact: inc.Impact, EarlierUpdates: inc.EarlierUpdates}
		for _, id := range ids {
			if n, ok := names[id]; ok {
				pub.Components = append(pub.Components, n)
			}
		}
		for i := len(inc.Updates) - 1; i >= 0; i-- {
			u := inc.Updates[i]
			u.At = u.At.In(loc)
			pub.Updates = append(pub.Updates, u)
		}
		if inc.ResolvedAt == nil {
			out.Incidents = append(out.Incidents, pub)
			continue
		}
		pub.ResolvedAt = inc.ResolvedAt.In(loc)
		out.PastIncidents = append(out.PastIncidents, pub)
	}
	spans := map[uuid.UUID][]incidentSpan{}
	for n, inc := range read.Timeline {
		for _, id := range inc.ComponentIDs {
			for _, sp := range inc.Spans {
				spans[id] = append(spans[id], incidentSpan{n, inc.Title, sp})
			}
		}
	}
	for id, pc := range pcs {
		dayIncidents(pc.Days, spans[id], now)
	}
}

// incidentSpan is one open stretch of the incident numbered n.
type incidentSpan struct {
	n     int
	title string
	span  IncidentSpan
}

// dayIncidents names on each day the incidents open some time that day
// (plan 5B R11), each incident once even with several spans that day
// (two incidents of one title count twice: fix round 1, finding 8), at
// most maxDayIncidents; MoreIncidents counts the rest.
func dayIncidents(days []Day, spans []incidentSpan, now time.Time) {
	if len(spans) == 0 {
		return
	}
	for i := range days {
		from, to := days[i].Date, days[i].Date.AddDate(0, 0, 1)
		var seen []int
		var titles []string
		for _, s := range spans {
			end := s.span.End
			if end.IsZero() {
				end = now
			}
			if s.span.Start.Before(to) && end.After(from) && !slices.Contains(seen, s.n) {
				seen = append(seen, s.n)
				titles = append(titles, s.title)
			}
		}
		if len(titles) > maxDayIncidents {
			days[i].MoreIncidents = len(titles) - maxDayIncidents
			titles = titles[:maxDayIncidents]
		}
		days[i].Incidents = titles
	}
}
