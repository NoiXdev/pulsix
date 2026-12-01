package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/incidents"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// NewIncidents wires the incidents service (plan 5B) with the monitoring
// groups' membership for its suggestions (R8).
func NewIncidents(d *db.DB, checksSvc *checks.Service) *incidents.Service {
	return incidents.NewService(incidents.NewSQLStore(d), incidentMembership{checks: checksSvc})
}

// incidentMembership adapts checks.Service to incidents.Membership.
type incidentMembership struct{ checks *checks.Service }

func (m incidentMembership) GroupsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]uuid.UUID, error) {
	gs, err := m.checks.GroupsForHost(ctx, orgID, hostID)
	if err != nil {
		return nil, err
	}
	out := make([]uuid.UUID, len(gs))
	for i, g := range gs {
		out[i] = g.ID
	}
	return out, nil
}

func (m incidentMembership) GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error) {
	hs, err := m.checks.GroupMembers(ctx, orgID, groupID)
	if errors.Is(err, checks.ErrNotFound) {
		return nil, incidents.ErrNotFound
	}
	return hs, err
}

// NewStatusIncidents adapts the incidents to statuspages.Incidents (plan
// 5B R9): only the title, status, impact, the page's component ids, the
// updates' status, body and time and the open spans cross over.
func NewStatusIncidents(svc *incidents.Service) statuspages.Incidents {
	return statusIncidents{svc: svc}
}

type statusIncidents struct{ svc *incidents.Service }

func (s statusIncidents) PageIncidents(ctx context.Context, orgID, pageID uuid.UUID, since time.Time) ([]statuspages.PageIncident, error) {
	list, err := s.svc.PageIncidents(ctx, orgID, pageID, since)
	if err != nil {
		return nil, fmt.Errorf("page incidents: %w", err)
	}
	out := make([]statuspages.PageIncident, len(list))
	for i, inc := range list {
		p := statuspages.PageIncident{Title: inc.Title, Status: string(inc.Status), Impact: statuspages.IncidentImpact(inc.Impact), ResolvedAt: inc.ResolvedAt}
		for _, c := range inc.Components {
			p.ComponentIDs = append(p.ComponentIDs, c.ID)
		}
		for _, u := range inc.Updates {
			p.Updates = append(p.Updates, statuspages.PublicUpdate{Status: string(u.Status), Body: u.Body, At: u.CreatedAt})
		}
		for _, sp := range incidents.OpenSpans(inc.Updates) {
			p.Spans = append(p.Spans, statuspages.IncidentSpan{Start: sp.Start, End: sp.End})
		}
		out[i] = p
	}
	return out, nil
}
