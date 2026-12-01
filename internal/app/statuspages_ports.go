package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/statusweb"
)

// NewStatusPages wires the status pages service (plan 5A-1): its store,
// and the state function over the evaluated states, the monitoring
// groups' membership and the maintenance windows. 5A-2's renderer and
// roll-up ticker take its state function from the result
// (Service.Evaluator).
//
// opts carry the rest, such as the announced maintenance (plan 5A-3,
// NewStatusAnnouncements).
func NewStatusPages(d *db.DB, checksSvc *checks.Service, windows WindowReader, addr statuspages.Addresses, opts ...statuspages.Option) *statuspages.Service {
	store := statuspages.NewSQLStore(d)
	eval := statuspages.NewEvaluator(store, statusGroupMembers{checks: checksSvc}, NewStatusMaintenance(windows))
	return statuspages.NewService(store, eval, addr, opts...)
}

// NewStatusAnnouncements adapts the maintenance windows' announcements to
// statuspages.Announcements (plan 5A-3 R8, R9): only the public title,
// text and times cross over.
func NewStatusAnnouncements(m *maintenance.Service) statuspages.Announcements {
	return statusAnnouncements{m: m}
}

type statusAnnouncements struct{ m *maintenance.Service }

func (a statusAnnouncements) Announcements(ctx context.Context, orgID, pageID uuid.UUID) ([]statuspages.PublicMaintenance, error) {
	list, err := a.m.Announcements(ctx, orgID, pageID)
	if err != nil {
		return nil, fmt.Errorf("announced maintenance: %w", err)
	}
	out := make([]statuspages.PublicMaintenance, len(list))
	for i, l := range list {
		out[i] = statuspages.PublicMaintenance{Title: l.Title, Text: l.Text, Start: l.Start, End: l.End, Active: l.Active}
	}
	return out, nil
}

// WindowReader is the alerts store's window resolution for many hosts at
// once: organization, host, inventory group with its ancestors, monitoring
// group and cluster windows active at now, in one statement
// (alerts.SQLStore.WindowsForHosts, plan 5A-2 R16).
type WindowReader interface {
	WindowsForHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, now time.Time) (map[uuid.UUID][]maintenance.Occurrence, error)
}

// NewStatusMaintenance adapts the alerts store's window resolution to
// statuspages.MaintenanceCover.
func NewStatusMaintenance(windows WindowReader) statuspages.MaintenanceCover {
	return statusMaintenance{windows: windows}
}

type statusMaintenance struct{ windows WindowReader }

// HostsUnderMaintenance implements statuspages.MaintenanceCover (5A-1
// R10): a host is under maintenance while an active window with reason
// maintenance covers it, through the same target resolution that mutes
// alerts. A silence window only mutes notifications; nobody is working on
// anything, so it does not count. All hosts are looked up together, so
// the roll-up's minute over an organization costs one window read, not
// one per server (5A-2 R16).
func (m statusMaintenance) HostsUnderMaintenance(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, at time.Time) (map[uuid.UUID]bool, error) {
	out := make(map[uuid.UUID]bool)
	byHost, err := m.windows.WindowsForHosts(ctx, orgID, hostIDs, at)
	if err != nil {
		return nil, fmt.Errorf("maintenance windows of %d hosts: %w", len(hostIDs), err)
	}
	for h, occ := range byHost {
		for _, o := range occ {
			if o.Reason == maintenance.ReasonMaintenance || o.Reason == "" {
				out[h] = true
				break
			}
		}
	}
	return out, nil
}

// statusGroupMembers adapts checks.Service.GroupMembers (selector matches +
// added − excluded, backlog 4.1) to statuspages.GroupMembers.
type statusGroupMembers struct{ checks *checks.Service }

func (g statusGroupMembers) GroupMembers(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error) {
	m, err := g.checks.GroupMembers(ctx, orgID, groupID)
	if errors.Is(err, checks.ErrNotFound) {
		return nil, statuspages.ErrNotFound
	}
	return m, err
}

// statusHandlers places the status pages (plan 5A-2 R3, the rollout
// links' one-public-door rule): without their own listener the main one
// serves them; with it, only that listener does, and the main listener
// answers page hosts the one 404 through guard (plan 5C-2 R12).
func statusHandlers(statusListen string, h *statusweb.Handler) (onMain, guard api.StatusWeb, separate http.Handler) {
	if statusListen != "" {
		return nil, h.Refusing(), h
	}
	return h, nil, nil
}

// MailConfigured is what CanMail asks; *mail.SMTP satisfies it.
type MailConfigured interface {
	Configured(ctx context.Context) (bool, error)
}

// CanMail is statuspages.WithSubscriptions' check (plan 5C-3 R8): the
// public page offers the subscription form only while the installation has
// mail settings. A settings read that fails offers no form.
func CanMail(m MailConfigured) func(ctx context.Context) bool {
	return func(ctx context.Context) bool {
		ok, err := m.Configured(ctx)
		return err == nil && ok
	}
}
