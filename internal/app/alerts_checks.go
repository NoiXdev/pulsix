package app

import (
	"time"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/hosts"
)

// AlertsAndChecks is the alert service and the check service, wired to
// each other: each needs the other, so they are built together here, by
// Build and by the API test server alike, and the two cannot drift.
type AlertsAndChecks struct {
	AlertsStore *alerts.SQLStore
	Alerts      *alerts.Service
	ChecksStore *checks.SQLStore
	Checks      *checks.Service
}

// NewAlertsAndChecks builds both over d. The alert service is the check
// service's closer for forgotten items (backlog 3.12b). The check service
// expands monitoring groups through hostsSvc and resolves from inputs
// cached per organization under its resolve generation (backlog 3.19).
// The alert store resolves monitoring-group windows through the same
// membership alert routing reads (backlog 4.13). opts are the caller's
// further check options (the probe write policy).
func NewAlertsAndChecks(d *db.DB, hostsSvc *hosts.Service, opts ...checks.Option) AlertsAndChecks {
	alertsStore := alerts.NewSQLStore(d)
	alertsSvc := alerts.NewService(alertsStore, time.Now)
	checksStore := checks.NewSQLStore(d)
	// The checks defined in hosts' agent.yaml (backlog 3.5a) resolve from
	// what each agent last reported in its heartbeat; this read needs none
	// of the agent service's ports, so a plain one over d serves it.
	all := append([]checks.Option{
		checks.WithAlertCloser(alertsSvc),
		checks.WithMatcher(NewChecksHostMatcher(hostsSvc)),
		checks.WithHostRoster(NewChecksHostRoster(hostsSvc)),
		checks.WithLocalChecks(NewChecksLocalChecks(agents.NewService(agents.NewSQLStore(d)))),
		checks.WithResolveCache(checksStore, checks.DefaultResolveCacheMaxAge),
	}, opts...)
	checksSvc := checks.NewService(checksStore, all...)
	alertsStore.SetMonitoringGroups(NewAlertRouteGroups(checksSvc))
	return AlertsAndChecks{AlertsStore: alertsStore, Alerts: alertsSvc, ChecksStore: checksStore, Checks: checksSvc}
}
