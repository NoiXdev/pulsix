// The read half of Service: one alert with its timeline (Get), the list
// in its two paging modes, and the mute verdicts they label rows with.
// Split out of service.go (backlog 3.133a fix round 1, N2).
package alerts

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/paging"
)

// suppression computes Mute's verdict for one alert, fetching the windows
// that cover its host right now — or, when cache is non-nil, reusing a
// prior fetch for the same host within this same call. Get passes a nil
// cache (exactly one alert, nothing to reuse); List passes one shared
// across every row.
//
// Review finding (Important) corrected an earlier version of this
// comment, which argued *against* caching on the grounds that "a window
// can start or end between two alerts' own lookups" — backwards: List
// pins `now` once (its own caller, below) and hands the identical instant
// to every Mute either way, so two alerts on the same host already get
// the same verdict as of the same instant whether or not the windows
// fetch is shared. Sharing it is strictly more consistent, not less, and
// turns what was an unbounded N+1 — one recursive CTE per alert, for
// every alert List returns — into one fetch per distinct host.
func (s *Service) suppression(ctx context.Context, orgID uuid.UUID, a Alert, now time.Time, cache map[MuteTarget][]maintenance.Occurrence) (Suppression, error) {
	if a.ClosedAt != nil {
		// A closed episode cannot be muted: suppression answers "would
		// this notify right now", and a closed alert will never notify
		// again whatever window covers its host (v0.4a final review, Minor
		// 8). Computing it anyway rendered a resolved alert on a host
		// currently in maintenance as "Muted — in maintenance until …",
		// which reads as a claim about an episode that ended hours ago,
		// and cost a recursive-CTE fetch per distinct host to produce.
		return Suppression{}, nil
	}
	target := a.Subject.MuteTarget()
	windows, ok := cache[target]
	if !ok {
		var err error
		windows, err = s.store.WindowsFor(ctx, orgID, target, now)
		if err != nil {
			return Suppression{}, fmt.Errorf("windows for %+v: %w", target, err)
		}
		if cache != nil {
			cache[target] = windows
		}
	}
	return Mute(a, windows, now), nil
}

// List returns one page of the organization's alerts matching f, each with
// its own Suppression, plus the cursor for the next page (empty when there
// is none). Muted has no SQL column to filter on (Filter's own doc
// comment) — it is applied here, after Mute has run for the row. now is
// pinned once, and the per-host windows cache is shared across every row
// (suppression's own doc comment) — one WindowsFor call per distinct
// host among the results, not one per alert.
//
// The page is bounded because the alerts table is not: it has no retention
// policy by design (an alert must outlive check_state_changes' 90 days),
// so an unpaginated list grew without limit and Mute ran over all of it
// (v0.4a final review, Important). limit is clamped here rather than at
// the transport, the same place hosts.Service.ListHosts clamps its own.
//
// The Muted filter is applied AFTER the page is cut, so a page can come
// back shorter than limit — occasionally even empty — while next is still
// non-empty. That is deliberate and the cursor stays correct either way:
// it is encoded from the last row the QUERY returned, not the last row
// this filter kept, so following it never skips an alert. A caller that
// filters on muted should follow the cursor until it comes back empty
// rather than until a page looks short, which is what useAlerts'
// infinite query already does.
func (s *Service) List(ctx context.Context, orgID uuid.UUID, f Filter, cursor string, limit int) ([]View, string, error) {
	rows, next, err := s.store.ListAlerts(ctx, orgID, f, cursor, clampLimit(limit))
	if err != nil {
		return nil, "", fmt.Errorf("list alerts: %w", err)
	}
	now := s.clock()
	cache := map[MuteTarget][]maintenance.Occurrence{}
	out := make([]View, 0, len(rows))
	for _, a := range rows {
		sup, err := s.suppression(ctx, orgID, a.Alert, now, cache)
		if err != nil {
			return nil, "", err
		}
		if f.Muted != nil && *f.Muted != sup.Muted {
			continue
		}
		out = append(out, View{Alert: a.Alert, HostName: a.HostName, ClusterName: a.ClusterName, VantageName: a.VantageName, Suppression: sup, NotSeenSince: NotSeenSince(a)})
	}
	return out, next, nil
}

// ListPage returns one offset page of the organization's alerts matching f,
// each with its Suppression, and the number of matches in all (backlog 3.97).
// Unlike List it filters on Muted in the database, so the total is right: it
// first works out which hosts a maintenance or silence window covers right
// now, through the same Mute that labels the rows, and hands the store those
// ids with the instant they are valid for. now is pinned once for the filter
// and the labels alike. Without a muted filter no host list is built.
func (s *Service) ListPage(ctx context.Context, orgID uuid.UUID, f Filter, p paging.Page) ([]View, int, error) {
	now := s.clock()
	m := MuteQuery{Now: now}
	cache := map[MuteTarget][]maintenance.Occurrence{}
	if f.Muted != nil {
		ids, err := s.mutedHostIDs(ctx, orgID, f, now, cache)
		if err != nil {
			return nil, 0, err
		}
		m.HostIDs = ids
		if m.AlertIDs, err = s.mutedHostlessAlertIDs(ctx, orgID, f, now, cache); err != nil {
			return nil, 0, err
		}
		vantages, err := s.mutedVantageAlertIDs(ctx, orgID, f, now, cache)
		if err != nil {
			return nil, 0, err
		}
		m.AlertIDs = append(m.AlertIDs, vantages...)
	}
	rows, total, err := s.store.ListAlertsPage(ctx, orgID, f, m, p)
	if err != nil {
		return nil, 0, fmt.Errorf("list alerts page: %w", err)
	}
	out := make([]View, 0, len(rows))
	for _, a := range rows {
		sup, err := s.suppression(ctx, orgID, a.Alert, now, cache)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, View{Alert: a.Alert, HostName: a.HostName, ClusterName: a.ClusterName, VantageName: a.VantageName, Suppression: sup, NotSeenSince: NotSeenSince(a)})
	}
	return out, total, nil
}

// mutedHostIDs returns the hosts with an open alert that a maintenance or
// silence window covers at now: for each candidate host, the windows covering
// it, then Mute's verdict on an alert with no snooze of its own, so the SQL
// filter and the row labels cannot disagree about a window. The windows it
// fetched are stored in cache, which ListPage then hands to suppression: the
// labels use exactly the snapshot the filter used. Candidates are the open
// alert hosts, or just f.HostID when set; none when only closed alerts are
// asked for (a closed alert is never muted).
func (s *Service) mutedHostIDs(ctx context.Context, orgID uuid.UUID, f Filter, now time.Time, cache map[MuteTarget][]maintenance.Occurrence) ([]uuid.UUID, error) {
	muted := []uuid.UUID{}
	if f.Open != nil && !*f.Open {
		return muted, nil
	}
	var hostIDs []uuid.UUID
	if f.HostID != nil {
		hostIDs = []uuid.UUID{*f.HostID}
	} else {
		var err error
		if hostIDs, err = s.store.OpenAlertHostIDs(ctx, orgID); err != nil {
			return nil, fmt.Errorf("open alert hosts: %w", err)
		}
	}
	for _, h := range hostIDs {
		windows, err := s.store.WindowsFor(ctx, orgID, HostTarget(h), now)
		if err != nil {
			return nil, fmt.Errorf("windows for host %s: %w", h, err)
		}
		cache[HostTarget(h)] = windows
		if Mute(Alert{}, windows, now).Muted {
			muted = append(muted, h)
		}
	}
	return muted, nil
}

// Get returns one alert with its Suppression and its timeline: the
// alert's own alert_events merged with the check_state_changes rows
// inside [OpenedAt, ClosedAt] (mergeTimeline, timeline.go) — or, for a
// still-open alert, [OpenedAt, now), since there is no ClosedAt yet to
// bound it. A host-scope alert (alert.go's own ScopeHost) never reaches
// StateChanges at all: check_host_states is a roll-up with no change log,
// so its timeline is its own events only, by construction rather than by
// a query that happens to match nothing.
func (s *Service) Get(ctx context.Context, orgID, id uuid.UUID) (Detail, error) {
	a, err := s.store.GetAlert(ctx, orgID, id)
	if err != nil {
		return Detail{}, err
	}
	now := s.clock()
	sup, err := s.suppression(ctx, orgID, a.Alert, now, nil)
	if err != nil {
		return Detail{}, err
	}
	events, err := s.store.Events(ctx, orgID, a.ID)
	if err != nil {
		return Detail{}, fmt.Errorf("get alert %s events: %w", id, err)
	}
	var changes []StateChange
	// A merged alert has no single tuple behind it: its reporters stand in
	// for the state history (backlog 3.133a).
	var reporters []Reporter
	if cs, ok := s.store.(ClusterStore); ok && a.Subject.Merged() {
		if reporters, err = cs.Reporters(ctx, orgID, a.Alert); err != nil {
			return Detail{}, fmt.Errorf("get alert %s reporters: %w", id, err)
		}
	}
	if a.Subject.Scope == ScopeTuple && !a.Subject.Merged() {
		to := now
		if a.ClosedAt != nil {
			to = *a.ClosedAt
		}
		changes, err = s.store.StateChanges(ctx, orgID, a.Subject, a.OpenedAt, to)
		if err != nil {
			return Detail{}, fmt.Errorf("get alert %s state changes: %w", id, err)
		}
	}
	var hold string
	if s.ledger != nil {
		hold, err = s.ledger.NotifyStatusForAlert(ctx, orgID, a.ID)
		if err != nil {
			return Detail{}, fmt.Errorf("get alert %s notify hold: %w", id, err)
		}
	}
	return Detail{
		View:     View{Alert: a.Alert, HostName: a.HostName, ClusterName: a.ClusterName, VantageName: a.VantageName, Suppression: sup, NotSeenSince: NotSeenSince(a)},
		Timeline: mergeTimeline(events, changes), NotificationHold: hold, Reporters: reporters,
	}, nil
}

// VantageStore is the store's read of the open per-vantage alerts of
// agents (backlog 3.77 R14), asserted like ClusterStore: a store without
// it answers the muted filter by target hosts alone.
type VantageStore interface {
	OpenAgentVantageAlerts(ctx context.Context, orgID uuid.UUID) ([]Alert, error)
}

// mutedVantageAlertIDs is mutedHostIDs for the open alerts of an agent's
// vantage point (backlog 3.77 R14): a window on the probing agent's host
// mutes them too. Each is decided by its target host's windows and its
// agent host's, taken from cache (mutedHostIDs has looked every open alert's
// host up already) or looked up once per host, merged by window — the same
// union the store's own lookup of such a target returns. The merged answer
// is cached under the alert's target for the rows' labels. None for closed
// alerts only (fix round 2, A: one lookup per distinct host, not two per
// distinct pair).
func (s *Service) mutedVantageAlertIDs(ctx context.Context, orgID uuid.UUID, f Filter, now time.Time, cache map[MuteTarget][]maintenance.Occurrence) ([]uuid.UUID, error) {
	muted := []uuid.UUID{}
	vs, ok := s.store.(VantageStore)
	if !ok || (f.Open != nil && !*f.Open) {
		return muted, nil
	}
	open, err := vs.OpenAgentVantageAlerts(ctx, orgID)
	if err != nil {
		return nil, err
	}
	hostWindows := func(h uuid.UUID) ([]maintenance.Occurrence, error) {
		if w, ok := cache[HostTarget(h)]; ok {
			return w, nil
		}
		w, err := s.store.WindowsFor(ctx, orgID, HostTarget(h), now)
		if err != nil {
			return nil, fmt.Errorf("windows for host %s: %w", h, err)
		}
		cache[HostTarget(h)] = w
		return w, nil
	}
	for _, a := range open {
		if f.HostID != nil && a.Subject.HostID != *f.HostID {
			continue
		}
		target := a.Subject.MuteTarget()
		windows, ok := cache[target]
		if !ok {
			own, err := hostWindows(target.HostID)
			if err != nil {
				return nil, err
			}
			agent, err := hostWindows(target.VantageHostID)
			if err != nil {
				return nil, err
			}
			windows = mergeWindows(own, agent)
			cache[target] = windows
		}
		if Mute(Alert{}, windows, now).Muted {
			muted = append(muted, a.ID)
		}
	}
	return muted, nil
}

// mergeWindows is a and the windows of b not already in a.
func mergeWindows(a, b []maintenance.Occurrence) []maintenance.Occurrence {
	out := slices.Clone(a)
	for _, w := range b {
		if !slices.ContainsFunc(out, func(o maintenance.Occurrence) bool { return o.WindowID == w.WindowID }) {
			out = append(out, w)
		}
	}
	return out
}
