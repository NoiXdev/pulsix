package statuspages

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Incident limits on the public page (plan 5B R12).
const (
	// PastIncidentWindow is how long a resolved incident stays listed.
	PastIncidentWindow = 14 * 24 * time.Hour
	// MaxPublicIncidents bounds each of the open and past lists; the
	// banner and the markers count every open incident.
	MaxPublicIncidents = 20
	// maxDayIncidents is how many titles a day's tooltip names.
	maxDayIncidents = 3
)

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
	// PageIncidents lists the page's incidents still open or resolved
	// since since, with their affected component ids (this page's only),
	// updates oldest first and open spans.
	PageIncidents(ctx context.Context, orgID, pageID uuid.UUID, since time.Time) ([]PageIncident, error)
}

// PageIncident is an incident as the page reads it: nothing but what its
// author wrote, the affected components and its times.
type PageIncident struct {
	Title        string
	Status       string
	Impact       IncidentImpact
	ComponentIDs []uuid.UUID
	// Updates are oldest first.
	Updates []PublicUpdate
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
func applyIncidents(out *PublicPage, list []PageIncident, comps []Component, pcs map[uuid.UUID]*PublicComponent, now time.Time, loc *time.Location) {
	names := make(map[uuid.UUID]string, len(comps))
	order := make(map[uuid.UUID]int, len(comps))
	for i, c := range comps {
		names[c.ID], order[c.ID] = c.DisplayName, i
	}
	spans := map[uuid.UUID][]titledSpan{}
	for _, inc := range list {
		ids := slices.Clone(inc.ComponentIDs)
		slices.SortStableFunc(ids, func(a, b uuid.UUID) int { return order[a] - order[b] })
		pub := PublicIncident{Title: inc.Title, Status: inc.Status, Impact: inc.Impact}
		for _, id := range ids {
			if n, ok := names[id]; ok {
				pub.Components = append(pub.Components, n)
			}
			for _, sp := range inc.Spans {
				spans[id] = append(spans[id], titledSpan{inc.Title, sp})
			}
		}
		for i := len(inc.Updates) - 1; i >= 0; i-- {
			u := inc.Updates[i]
			u.At = u.At.In(loc)
			pub.Updates = append(pub.Updates, u)
		}
		switch {
		case inc.ResolvedAt == nil:
			out.Overall = raise(out.Overall, inc.Impact)
			for _, id := range ids {
				if pc := pcs[id]; pc != nil {
					pc.Incident = true
				}
			}
			out.Incidents = append(out.Incidents, pub)
		case !inc.ResolvedAt.Before(now.Add(-PastIncidentWindow)):
			pub.ResolvedAt = inc.ResolvedAt.In(loc)
			out.PastIncidents = append(out.PastIncidents, pub)
		}
	}
	slices.SortStableFunc(out.PastIncidents, func(a, b PublicIncident) int { return b.ResolvedAt.Compare(a.ResolvedAt) })
	if len(out.Incidents) > MaxPublicIncidents {
		out.Incidents = out.Incidents[:MaxPublicIncidents]
	}
	if len(out.PastIncidents) > MaxPublicIncidents {
		out.PastIncidents = out.PastIncidents[:MaxPublicIncidents]
	}
	for id, pc := range pcs {
		dayIncidents(pc.Days, spans[id], now)
	}
}

type titledSpan struct {
	title string
	span  IncidentSpan
}

// dayIncidents names on each day the incidents open some time that day
// (plan 5B R11), each once, at most maxDayIncidents; More counts the
// rest.
func dayIncidents(days []Day, spans []titledSpan, now time.Time) {
	if len(spans) == 0 {
		return
	}
	for i := range days {
		from, to := days[i].Date, days[i].Date.AddDate(0, 0, 1)
		var titles []string
		for _, s := range spans {
			end := s.span.End
			if end.IsZero() {
				end = now
			}
			if s.span.Start.Before(to) && end.After(from) && !slices.Contains(titles, s.title) {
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
