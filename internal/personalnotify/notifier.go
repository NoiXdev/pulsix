package personalnotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Tuning (plan R16).
const (
	// DefaultInterval is how often each manager ticks.
	DefaultInterval = 15 * time.Second
	// batch bounds each working set of one organization's pass, and the
	// organizations of one tick.
	batch = 500
	// lockPrefix namespaces the per-organization lock, as the route
	// follower's does.
	lockPrefix = "personalnotify:"
	// HeldInterval is how often held announcements are re-checked against
	// their mutes: the route follower's cadence, so a maintenance window
	// holding many alerts costs no more reads than it does there.
	HeldInterval = time.Minute
)

// AlertSource reads an alert and the windows muting it (alerts.SQLStore
// with the monitoring groups wired): the route follower's mute gate.
type AlertSource interface {
	GetAlert(ctx context.Context, orgID, id uuid.UUID) (alerts.AlertWithHost, error)
	WindowsFor(ctx context.Context, orgID uuid.UUID, t alerts.MuteTarget, now time.Time) ([]maintenance.Occurrence, error)
}

// GroupReader is the monitoring groups a host is in now, with their
// priorities (checks.Service.GroupsForHost through the 3.19 cache).
type GroupReader interface {
	GroupsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]notifyprefs.GroupRef, error)
}

// Notifier turns alert events and queued notices into in-app items.
type Notifier struct {
	d      *db.DB
	alerts AlertSource
	groups GroupReader
	now    func() time.Time
	newID  func() uuid.UUID
	log    *slog.Logger

	// heldMu guards heldAt: when each organization's held announcements
	// were last re-checked by this manager.
	heldMu sync.Mutex
	heldAt map[uuid.UUID]time.Time
}

// NewNotifier wires the notifier; nil now, newID and log take defaults.
func NewNotifier(d *db.DB, src AlertSource, groups GroupReader, now func() time.Time, newID func() uuid.UUID, log *slog.Logger) *Notifier {
	if now == nil {
		now = time.Now
	}
	if newID == nil {
		newID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	if log == nil {
		log = slog.Default()
	}
	return &Notifier{d: d, alerts: src, groups: groups, now: now, newID: newID, log: log, heldAt: map[uuid.UUID]time.Time{}}
}

// Run ticks every interval (DefaultInterval when zero) until ctx ends; a
// panic in a tick is logged and the next tick runs.
func (n *Notifier) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.tickSafely(ctx)
		}
	}
}

func (n *Notifier) tickSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			n.log.ErrorContext(ctx, "personal notification tick panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if err := n.Tick(ctx); err != nil && ctx.Err() == nil {
		n.log.ErrorContext(ctx, "personal notification tick failed", "err", err)
	}
}

// Tick runs one pass for every organization with something to do; one
// organization's failure is logged and the others go on.
func (n *Notifier) Tick(ctx context.Context) error {
	orgs, err := gen.New(n.d).PersonalNotifyCandidates(ctx, gen.PersonalNotifyCandidatesParams{Since: n.now().Add(-Lookback), Lim: batch})
	if err != nil {
		return fmt.Errorf("list personal notification candidates: %w", err)
	}
	for _, org := range orgs {
		if ctx.Err() != nil {
			return nil
		}
		if err := n.Pass(ctx, org); err != nil {
			n.log.ErrorContext(ctx, "personal notification pass failed", "org", org, "err", err)
		}
	}
	return nil
}

// Pass is one organization's work in one transaction under the
// organization's advisory lock, so several managers are safe: the alert
// events (forward and held), the queued notices, the fan-out, the items
// and the told record commit together or not at all. Alerts, mutes and
// group membership are read on the pool, as the route follower reads
// them; the pass's own tables are read and written in the transaction.
func (n *Notifier) Pass(ctx context.Context, org uuid.UUID) error {
	tx, err := n.d.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin personal notification pass: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, lockPrefix+org.String()).Scan(&locked); err != nil {
		return fmt.Errorf("acquire personal notification lock: %w", err)
	}
	if !locked {
		return nil
	}
	q := gen.New(tx)
	now := n.now()
	if _, err := q.ExpirePersonalAlertHeld(ctx, gen.ExpirePersonalAlertHeldParams{OrgID: org, Now: now}); err != nil {
		return fmt.Errorf("expire held announcements: %w", err)
	}
	p := &pass{n: n, q: q, org: org, now: now, alerts: map[uuid.UUID]*alerts.AlertWithHost{},
		windows: map[alerts.MuteTarget][]maintenance.Occurrence{}, groups: map[uuid.UUID][]notifyprefs.GroupRef{},
		announced: map[uuid.UUID]bool{}}
	if err := p.alertEvents(ctx); err != nil {
		return err
	}
	if err := p.queued(ctx); err != nil {
		return err
	}
	if err := p.deliver(ctx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit personal notification pass: %w", err)
	}
	return nil
}

// heldDue reports whether org's held announcements are due for a re-check
// at now, and if so counts this as the check.
func (n *Notifier) heldDue(org uuid.UUID, now time.Time) bool {
	n.heldMu.Lock()
	defer n.heldMu.Unlock()
	if last, ok := n.heldAt[org]; ok && now.Sub(last) < HeldInterval {
		return false
	}
	n.heldAt[org] = now
	return true
}

// pass is one organization's working state, cached for the pass (plan
// R6: the host's groups are asked once per host).
type pass struct {
	n         *Notifier
	q         *gen.Queries
	org       uuid.UUID
	now       time.Time
	alerts    map[uuid.UUID]*alerts.AlertWithHost
	windows   map[alerts.MuteTarget][]maintenance.Occurrence
	groups    map[uuid.UUID][]notifyprefs.GroupRef
	announced map[uuid.UUID]bool
	notices   []Notice
	resolved  []uuid.UUID
}

type alertEvent struct {
	id, alert uuid.UUID
	kind      alerts.EventKind
	held      bool
}

// alertEvents decides the forward and the held events. Both sets are read
// before anything is written, so an event held now is not offered again
// in this same pass.
func (p *pass) alertEvents(ctx context.Context) error {
	fwd, err := p.q.UndecidedPersonalAlertEvents(ctx, gen.UndecidedPersonalAlertEventsParams{OrgID: p.org, Since: p.now.Add(-Lookback), Lim: batch})
	if err != nil {
		return fmt.Errorf("read alert events: %w", err)
	}
	var held []gen.HeldPersonalAlertEventsRow
	if p.n.heldDue(p.org, p.now) {
		if held, err = p.q.HeldPersonalAlertEvents(ctx, gen.HeldPersonalAlertEventsParams{OrgID: p.org, Lim: batch}); err != nil {
			return fmt.Errorf("read held announcements: %w", err)
		}
	}
	var evs []alertEvent
	for _, r := range fwd {
		evs = append(evs, alertEvent{id: r.EventID, alert: r.AlertID, kind: alerts.EventKind(r.Kind)})
	}
	for _, r := range held {
		evs = append(evs, alertEvent{id: r.EventID, alert: r.AlertID, kind: alerts.EventKind(r.Kind), held: true})
	}
	for _, ev := range evs {
		if err := p.alertEvent(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

func (p *pass) alertEvent(ctx context.Context, ev alertEvent) error {
	a, err := p.alert(ctx, ev.alert)
	if err != nil {
		return err
	}
	if a == nil {
		return p.record(ctx, ev, "done")
	}
	muted := false
	if announces(ev.kind) && a.ClosedAt == nil && a.AckAt == nil {
		if muted, err = p.muted(ctx, a); err != nil {
			return err
		}
	}
	switch decide(ev.kind, a.Alert, muted) {
	case verdictHold:
		if ev.held {
			return nil
		}
		return p.record(ctx, ev, "held")
	case verdictAnnounce:
		if !p.announced[a.ID] {
			p.announced[a.ID] = true
			p.notices = append(p.notices, alertNotice(*a, rowOf(a.Severity)))
		}
	case verdictResolve:
		if !slices.Contains(p.resolved, a.ID) {
			p.resolved = append(p.resolved, a.ID)
		}
	}
	return p.record(ctx, ev, "done")
}

func (p *pass) record(ctx context.Context, ev alertEvent, state string) error {
	if err := p.q.RecordPersonalAlertState(ctx, gen.RecordPersonalAlertStateParams{
		OrgID: p.org, AlertEventID: ev.id, State: state, DecidedAt: p.now,
	}); err != nil {
		return fmt.Errorf("record alert event %s: %w", ev.id, err)
	}
	return nil
}

// alert reads an alert once per pass; nil when it is gone (its events go
// with it, so this is only a race with a delete).
func (p *pass) alert(ctx context.Context, id uuid.UUID) (*alerts.AlertWithHost, error) {
	if a, ok := p.alerts[id]; ok {
		return a, nil
	}
	a, err := p.n.alerts.GetAlert(ctx, p.org, id)
	if errors.Is(err, alerts.ErrNotFound) {
		p.alerts[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read alert %s: %w", id, err)
	}
	p.alerts[id] = &a
	return &a, nil
}

// muted is the route follower's mute gate: alerts.Mute over the alert's
// snooze and the windows covering it now (silences, maintenance, group
// silences, vantage mutes).
func (p *pass) muted(ctx context.Context, a *alerts.AlertWithHost) (bool, error) {
	target := a.Subject.MuteTarget()
	windows, ok := p.windows[target]
	if !ok {
		var err error
		if windows, err = p.n.alerts.WindowsFor(ctx, p.org, target, p.now); err != nil {
			return false, fmt.Errorf("mute windows of alert %s: %w", a.ID, err)
		}
		p.windows[target] = windows
	}
	return alerts.Mute(a.Alert, windows, p.now).Muted, nil
}

// hostGroups is the host's monitoring groups, asked once per pass.
func (p *pass) hostGroups(ctx context.Context, host uuid.UUID) ([]notifyprefs.GroupRef, error) {
	if host == uuid.Nil || p.n.groups == nil {
		return nil, nil
	}
	if g, ok := p.groups[host]; ok {
		return g, nil
	}
	g, err := p.n.groups.GroupsForHost(ctx, p.org, host)
	if err != nil {
		return nil, fmt.Errorf("monitoring groups of host %s: %w", host, err)
	}
	p.groups[host] = g
	return g, nil
}

// queued takes the organization's queued notices.
func (p *pass) queued(ctx context.Context) error {
	rows, err := p.q.DequeuePersonalNotices(ctx, gen.DequeuePersonalNoticesParams{OrgID: p.org, Lim: batch})
	if err != nil {
		return fmt.Errorf("take queued notices: %w", err)
	}
	for _, r := range rows {
		nt := Notice{Event: notifyprefs.Event(r.Event), Link: r.Link}
		if err := decodeSubject(r.Subject, &nt.Subject); err != nil {
			return err
		}
		p.notices = append(p.notices, nt)
	}
	return nil
}

// deliver fans every notice out, writes the items, records who was told
// about an alert and forgets the told of resolved alerts.
func (p *pass) deliver(ctx context.Context) error {
	if len(p.notices) == 0 && len(p.resolved) == 0 {
		return nil
	}
	members, err := p.members(ctx)
	if err != nil {
		return err
	}
	rules, err := notifyprefs.LoadForOrg(ctx, p.q, p.org)
	if err != nil {
		return err
	}
	prefs := notifyprefs.NewPrefs(rules)
	var ds []delivery
	told := map[uuid.UUID][]uuid.UUID{}
	for _, nt := range p.notices {
		groups, err := p.hostGroups(ctx, nt.HostID)
		if err != nil {
			return err
		}
		users := fanOut(nt, members, prefs, p.org, groups, nil)
		for _, u := range users {
			ds = append(ds, delivery{user: u, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
		if nt.AlertID != uuid.Nil {
			told[nt.AlertID] = users
		}
	}
	more, err := p.resolve(ctx, members, prefs)
	if err != nil {
		return err
	}
	ds = append(ds, more...)
	if err := writeItems(ctx, p.q, p.org, ds, p.now, p.n.newID); err != nil {
		return err
	}
	for alert, users := range told {
		if len(users) == 0 {
			continue
		}
		if err := p.q.InsertPersonalAlertTold(ctx, gen.InsertPersonalAlertToldParams{OrgID: p.org, AlertID: alert, UserIds: users}); err != nil {
			return fmt.Errorf("record who was told about alert %s: %w", alert, err)
		}
	}
	return nil
}

// resolve tells the told persons of every resolved alert who want the
// resolved row, and forgets them.
func (p *pass) resolve(ctx context.Context, members []member, prefs *notifyprefs.Prefs) ([]delivery, error) {
	if len(p.resolved) == 0 {
		return nil, nil
	}
	rows, err := p.q.ListPersonalAlertTold(ctx, gen.ListPersonalAlertToldParams{OrgID: p.org, AlertIds: p.resolved})
	if err != nil {
		return nil, fmt.Errorf("read who was told: %w", err)
	}
	told := map[uuid.UUID]map[uuid.UUID]bool{}
	for _, r := range rows {
		if told[r.AlertID] == nil {
			told[r.AlertID] = map[uuid.UUID]bool{}
		}
		told[r.AlertID][r.UserID] = true
	}
	var ds []delivery
	for _, id := range p.resolved {
		if len(told[id]) == 0 {
			continue
		}
		a, err := p.alert(ctx, id)
		if err != nil || a == nil {
			return nil, err
		}
		nt := alertNotice(*a, notifyprefs.EventAlertResolved)
		groups, err := p.hostGroups(ctx, nt.HostID)
		if err != nil {
			return nil, err
		}
		for _, u := range fanOut(nt, members, prefs, p.org, groups, told[id]) {
			ds = append(ds, delivery{user: u, event: nt.Event, subject: nt.Subject, link: nt.Link})
		}
	}
	if err := p.q.DeletePersonalAlertTold(ctx, gen.DeletePersonalAlertToldParams{OrgID: p.org, AlertIds: p.resolved}); err != nil {
		return nil, fmt.Errorf("forget who was told: %w", err)
	}
	return ds, nil
}

func (p *pass) members(ctx context.Context) ([]member, error) {
	rows, err := p.q.ListPersonalNotifyRecipients(ctx, p.org)
	if err != nil {
		return nil, fmt.Errorf("read members: %w", err)
	}
	out := make([]member, len(rows))
	for i, r := range rows {
		extras := make([]tenancy.Permission, len(r.ExtraPermissions))
		for j, x := range r.ExtraPermissions {
			extras[j] = tenancy.Permission(x)
		}
		out[i] = member{user: r.UserID, role: tenancy.Role(r.Role), extras: extras}
	}
	return out, nil
}
