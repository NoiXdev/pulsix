package personalnotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// Tuning (plan R16; fix round 1, F2–F4).
const (
	// DefaultInterval is how often each manager ticks.
	DefaultInterval = 15 * time.Second
	// defaultBatch bounds each working set of one organization's pass: its
	// forward events, its held re-check and its queued notices. An
	// organization that fills its forward batch stays a candidate (its
	// backlog flag) until it has caught up.
	defaultBatch = 500
	// lockPrefix namespaces the per-organization lock, as the route
	// follower's does.
	lockPrefix = "personalnotify:"
	// HeldInterval is how often held announcements are re-checked against
	// their mutes: the route follower's cadence, so a maintenance window
	// holding many alerts costs no more reads than it does there.
	HeldInterval = time.Minute
	// CursorMargin is how far behind the cursor the event scan starts:
	// recorded_at is its transaction's start, so an event committed this
	// much after it was stamped is still found by the scan.
	CursorMargin = 5 * time.Minute
	// DeviceInterval is how often, at most, a device notice goes out per
	// organization while devices keep arriving: 3.137b's batch interval.
	DeviceInterval = 15 * time.Minute
)

// AlertSource reads an alert and the windows muting it (alerts.SQLStore
// with the monitoring groups wired): the route follower's mute gate, and
// the escalation anchor's LatestCoverageEnd — the latest end in (from, to]
// of any window stretch (silence or maintenance; host, group, monitoring
// group, cluster or vantage host) that covered the alert.
type AlertSource interface {
	GetAlert(ctx context.Context, orgID, id uuid.UUID) (alerts.AlertWithHost, error)
	WindowsFor(ctx context.Context, orgID uuid.UUID, t alerts.MuteTarget, now time.Time) ([]maintenance.Occurrence, error)
	LatestCoverageEnd(ctx context.Context, orgID uuid.UUID, t alerts.MuteTarget, from, to time.Time) (time.Time, bool, error)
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
	batch  int
	// mail says whether the installation's mail is set up; nil queues no
	// mail (4.44b R6).
	mail notifyprefs.Readiness
	// push queues browser pushes (4.44c); off while PULSIX_PUSH=off or
	// the installation's push keys are unusable.
	push bool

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
	return &Notifier{d: d, alerts: src, groups: groups, now: now, newID: newID, log: log, batch: defaultBatch, heldAt: map[uuid.UUID]time.Time{}}
}

// SetMail lets the notifier queue personal mails while r says the
// installation's mail is set up. Call it while wiring, before Run.
func (n *Notifier) SetMail(r notifyprefs.Readiness) { n.mail = r }

// SetPush lets the notifier queue browser pushes (4.44c R13). Call it
// while wiring, before Run.
func (n *Notifier) SetPush(on bool) { n.push = on }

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

// Tick runs one pass for every organization with something to do (fix
// round 1, F2): alert events recorded since the installation's cursor
// (less CursorMargin) and not yet decided, organizations whose last pass
// left events undecided, queued notices that are due, and then the
// organizations whose held announcements are due a re-check. There is no
// limit across organizations; each pass bounds its own work. The cursor
// moves to the database time the scan started at once every organization
// was passed or flagged for the next tick, so the scan reads only what was
// written since, never the history since the upgrade.
func (n *Notifier) Tick(ctx context.Context) error {
	q := gen.New(n.d)
	var started time.Time
	if err := n.d.QueryRow(ctx, `SELECT now()`).Scan(&started); err != nil {
		return fmt.Errorf("read the database clock: %w", err)
	}
	since := started.Add(-Lookback)
	cursor, err := q.GetPersonalNotifyCursor(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("read the personal notification cursor: %w", err)
	case cursor.Add(-CursorMargin).After(since):
		since = cursor.Add(-CursorMargin)
	}
	now := n.now()
	orgs, err := q.PersonalNotifyCandidates(ctx, gen.PersonalNotifyCandidatesParams{Since: since, DevicesDue: now.Add(-DeviceInterval)})
	if err != nil {
		return fmt.Errorf("list personal notification candidates: %w", err)
	}
	held, err := q.PersonalNotifyHeldOrgs(ctx)
	if err != nil {
		return fmt.Errorf("list organizations with held announcements: %w", err)
	}
	seen := make(map[uuid.UUID]bool, len(orgs))
	for _, o := range orgs {
		seen[o] = true
	}
	for _, o := range held {
		if !seen[o] && n.heldDuePeek(o, now) {
			seen[o] = true
			orgs = append(orgs, o)
		}
	}
	complete := true
	for _, org := range orgs {
		if ctx.Err() != nil {
			return nil
		}
		if err := n.Pass(ctx, org); err != nil {
			n.log.ErrorContext(ctx, "personal notification pass failed", "org", org, "err", err)
			// The organization stays a candidate past the cursor.
			if err := q.SetPersonalNotifyBacklog(ctx, gen.SetPersonalNotifyBacklogParams{OrgID: org, Backlog: true}); err != nil {
				n.log.ErrorContext(ctx, "personal notification: keep the organization for the next tick", "org", org, "err", err)
				complete = false
			}
		}
	}
	if !complete || ctx.Err() != nil {
		return nil
	}
	if err := q.AdvancePersonalNotifyCursor(ctx, started); err != nil {
		return fmt.Errorf("advance the personal notification cursor: %w", err)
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
		announced: map[announceKey]time.Time{}}
	if err := p.alertEvents(ctx); err != nil {
		return err
	}
	if err := p.queued(ctx); err != nil {
		return err
	}
	if err := p.deliver(ctx); err != nil {
		return err
	}
	if err := q.SetPersonalNotifyBacklog(ctx, gen.SetPersonalNotifyBacklogParams{OrgID: org, Backlog: p.backlog}); err != nil {
		return fmt.Errorf("record the backlog: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit personal notification pass: %w", err)
	}
	return nil
}

// heldDuePeek reports whether org's held announcements are due a re-check
// at now, without counting it as one.
func (n *Notifier) heldDuePeek(org uuid.UUID, now time.Time) bool {
	n.heldMu.Lock()
	defer n.heldMu.Unlock()
	last, ok := n.heldAt[org]
	return !ok || now.Sub(last) >= HeldInterval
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
