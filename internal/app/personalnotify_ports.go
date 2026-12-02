package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/personalnotify"
)

// personalGroups adapts checks.Service to personalnotify.GroupReader: the
// monitoring groups a host is in now (4.1 membership, through the 3.19
// cache when the service has it) with the priorities the person×group
// layer decides by (backlog 4.44a). Like alertRouteGroups, an error is
// passed on rather than read as "in no group".
type personalGroups struct{ checks checkGroupReader }

// NewPersonalGroups wires the adapter Build uses.
func NewPersonalGroups(svc *checks.Service) personalnotify.GroupReader {
	return personalGroups{checks: svc}
}

// GroupsForHost implements personalnotify.GroupReader.
func (p personalGroups) GroupsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]notifyprefs.GroupRef, error) {
	groups, err := p.checks.GroupsForHost(ctx, orgID, hostID)
	if err != nil {
		return nil, err
	}
	out := make([]notifyprefs.GroupRef, len(groups))
	for i, g := range groups {
		out[i] = notifyprefs.GroupRef{ID: g.ID, Priority: g.Priority, ParentID: g.Parent()}
	}
	return out, nil
}
