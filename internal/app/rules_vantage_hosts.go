package app

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/rules"
)

// hostGetter is the slice of hosts.Service the vantage check needs.
type hostGetter interface {
	GetHost(ctx context.Context, orgID, id uuid.UUID) (hosts.Host, error)
}

// rulesVantageHosts satisfies rules.VantageHosts over the hosts service
// (backlog 3.77 fix round 1): a rule's agent vantage must be a host of the
// rule's organization; another organization's host reads as not found.
type rulesVantageHosts struct{ hosts hostGetter }

// NewRulesVantageHosts adapts the hosts service for rules.WithVantageHosts.
func NewRulesVantageHosts(h hostGetter) rules.VantageHosts { return rulesVantageHosts{hosts: h} }

func (a rulesVantageHosts) HostInOrg(ctx context.Context, orgID, hostID uuid.UUID) (bool, error) {
	_, err := a.hosts.GetHost(ctx, orgID, hostID)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, hosts.ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}
