// The follower (spec docs/superpowers/specs/2026-10-12-v0.4b-alert-routes-
// design.md, "The follower"): the ticker that walks alert_events, decides
// who hears about each event, and hands one batch per channel to the
// notification outbox. Everything else in this package is a part it uses —
// Route and Validate (route.go), MatchRoutes and Channels (match.go), the
// route store (store_sql.go) and the ledger (ledger_sql.go).
//
// The one invariant the whole feature rests on: THE LEDGER WRITE AND THE
// ENQUEUE SHARE ONE TRANSACTION. UndecidedEvents is an anti-join, so a
// decided event is never looked at again; recording an event as 'sent'
// and then failing before its delivery row exists would drop an alert
// silently and permanently, with no retry, no log and no symptom but a
// person who was never told. Tick therefore opens exactly one
// transaction, runs every read, every RecordDecision and every Enqueue on
// it, and commits once at the end — or commits nothing, leaving every
// event undecided for the next tick to find again.
package alertroutes

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/oncall"
)

const (
	// DefaultFollowInterval is one tick per minute. The coalescing window
	// is the tick itself (decision 5), so this is also how long an alert
	// can wait before it is reported and how wide a batch can get.
	DefaultFollowInterval = time.Minute
	// DefaultFollowBatch bounds how many events one pass claims, in the
	// same spirit as rules.DefaultEvalBatch: a manager that has fallen
	// behind catches up over several ticks rather than in one pass long
	// enough to matter to everything else sharing the pool.
	DefaultFollowBatch = 500
	// MaxBatchItems bounds how many alerts one message lists; closed items
	// are dropped last (capItems, backlog 4.43).
	// notify.AlertBatch.Count is the number before truncation precisely so
	// a reader can tell a complete list from a capped one — the same
	// promise notify.MaxDigestSchedules already makes for the digest.
	MaxBatchItems = 50
	// followLockKeyPrefix namespaces this lock's key within hashtext's
	// output space, exactly as sshconf.chainLockKeyPrefix does for the
	// jump-host chain lock: without a distinct prefix,
	// hashtext(orgID.String()) would hash two unrelated per-organization
	// locks to the same key and serialize them against each other.
	followLockKeyPrefix = "alertroutes-follow:"
)

// Enqueuer is the delivery port: notify.Outbox.Enqueue, and nothing else
// of that package. It takes the caller's transaction because the ledger
// write and the enqueue must commit together (this file's own doc comment
// says why). Enqueue already opens a savepoint nested inside tx for its
// own statements, so a notification failure rolls back only the
// notification — but the error it returns still aborts this tick, which is
// what keeps a recorded 'sent' from outliving its message.
type Enqueuer interface {
	Enqueue(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string, ev notify.Event, channels []uuid.UUID) error
}

// RotationReader is the slice of internal/oncall the follower needs: given
// a rotation id, the cycle and the stand-ins covering it. The arithmetic
// that turns those into "who is on call at this instant" stays in that
// package (oncall.ChannelAt) — this port is only how the rows are read.
//
// It takes the caller's transaction for the same reason every other read
// in a tick does: the rotation's answer, the routes it is resolved
// against, and the ledger row that records the outcome all belong to one
// snapshot, so a handover committed halfway through a tick cannot split a
// batch between two people.
//
// Declared here rather than taken as *oncall.Store so a unit test can
// stand one in, the same shape GroupReader and Enqueuer already take.
type RotationReader interface {
	Resolve(ctx context.Context, tx pgx.Tx, orgID, rotationID uuid.UUID) (oncall.Rotation, []oncall.Exception, error)
}

// muteSource is the slice of internal/alerts the follower needs to answer
// "is this alert muted right now": the alert itself, for its own snooze
// fields, and the maintenance windows covering its host. Both halves go
// to alerts.Mute, which is the single place the three mute reasons are
// compared in their one strict order (alerts/mute.go) — re-deciding any
// of that here would be exactly the divergence backlog 4.30 had to settle
// once already.
//
// It is not a constructor argument: the follower builds it from the same
// *db.DB it is handed, because there is only one implementation that can
// be correct (alerts.SQLStore, whose occurrenceAt is unexported) and an
// injection point here would invite a second, hand-rolled suppression
// answer. Both reads run on the pool rather than on the tick's
// transaction, which is sound because the tick writes neither table.
type muteSource interface {
	GetAlert(ctx context.Context, orgID, id uuid.UUID) (alerts.AlertWithHost, error)
	WindowsFor(ctx context.Context, orgID uuid.UUID, t alerts.MuteTarget, now time.Time) ([]maintenance.Occurrence, error)
	// LatestCoverageEnd is the escalation pass's range form: the latest
	// end in (from, to] of any stretch that covered the host, false when
	// none ended there (backlog 4.41, follow_escalate.go's
	// foldMaintenanceAnchor).
	LatestCoverageEnd(ctx context.Context, orgID uuid.UUID, t alerts.MuteTarget, from, to time.Time) (time.Time, bool, error)
}

// Follower is the ticker. One per manager; the per-organization advisory
// lock (tryLock) is what makes several managers safe.
type Follower struct {
	d         *db.DB
	store     *Store
	groups    GroupReader
	rotations RotationReader
	mutes     muteSource
	enq       Enqueuer
	publicURL string
	now       func() time.Time
	log       *slog.Logger
	batch     int
}

// NewFollower wires the follower. groups is a GroupReader, not this
// package's own Service: the follower needs host→group membership and the
// enabled routes, has no use for route CRUD, and must NOT reuse
// Service.ForHost, which deliberately ignores a route's severity and
// event selections (its own doc comment says why) and would therefore
// route events no route actually asked for.
func NewFollower(d *db.DB, store *Store, groups GroupReader, rotations RotationReader, enq Enqueuer,
	publicURL string, now func() time.Time, log *slog.Logger) *Follower {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	// The mute gate resolves monitoring-group windows through the same
	// membership routing reads (backlog 4.13).
	mutes := alerts.NewSQLStore(d)
	mutes.SetMonitoringGroups(groups)
	return &Follower{
		d: d, store: store, groups: groups, rotations: rotations, mutes: mutes, enq: enq,
		publicURL: publicURL, now: now, log: log, batch: DefaultFollowBatch,
	}
}

// Run ticks every interval until ctx is cancelled, walking every
// organization each time. One organization's failure is logged and the
// pass moves on, so a single bad tenant cannot stop the rest — the same
// posture schedule.Retest takes for its own per-organization loop.
func (f *Follower) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultFollowInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f.pass(ctx)
		}
	}
}

// pass is one sweep over every organization.
func (f *Follower) pass(ctx context.Context) {
	orgs, err := f.store.ListOrgIDs(ctx)
	if err != nil {
		f.log.ErrorContext(ctx, "alert follower: list organizations", "err", err)
		return
	}
	for _, org := range orgs {
		if ctx.Err() != nil {
			return
		}
		if err := f.Tick(ctx, org); err != nil {
			f.log.ErrorContext(ctx, "alert follower: tick failed", "org", org, "err", err)
		}
	}
}

// Tick runs one organization's pass inside one transaction: take the
// per-organization advisory lock, retire suppressed rows whose alert has
// closed, read both passes' working sets, decide every event, and enqueue
// one batch per channel. A lock this tick did not get means another
// manager is already doing this organization's work, which is not an
// error — it returns nil and the other manager's commit is the one that
// counts.
func (f *Follower) Tick(ctx context.Context, orgID uuid.UUID) error {
	tx, err := f.d.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin alert follow tick: %w", err)
	}
	// Rollback on every path that does not reach Commit, on a context the
	// caller's cancellation cannot take away; after a successful Commit it
	// is a no-op that reports ErrTxClosed.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	locked, err := tryLock(ctx, tx, orgID)
	if err != nil {
		return err
	}
	if !locked {
		return nil
	}

	now := f.now()
	retired, err := f.store.ExpireClosedHeld(ctx, tx, orgID, now)
	if err != nil {
		return err
	}
	if retired > 0 {
		// Debug, not info: retiring rows is routine bookkeeping, and on a
		// tick that retires nothing — the overwhelming majority — there is
		// nothing to say at all. It is logged rather than dropped because
		// a sudden large count is the visible shape of "a maintenance
		// window swallowed a lot of alerts", which is otherwise a silent
		// fact about rows nobody will ever look at again.
		f.log.DebugContext(ctx, "alert follower: retired held rows whose alert closed",
			"org", orgID, "rows", retired)
	}
	routes, err := f.store.ListEnabled(ctx, tx, orgID)
	if err != nil {
		return err
	}

	// Both working sets are read before a single decision is written, so
	// they stay disjoint: a forward-pass event recorded 'suppressed' or
	// 'deferred' here must not immediately reappear in this same tick's
	// catch-up set, where it would be re-resolved against the identical
	// `now` for the identical verdict.
	forward, err := f.store.UndecidedEvents(ctx, tx, orgID, f.batch)
	if err != nil {
		return err
	}
	caught, err := f.store.CatchUpEvents(ctx, tx, orgID, f.batch)
	if err != nil {
		return err
	}

	r := &resolution{f: f, tx: tx, orgID: orgID, now: now, routes: routes,
		groups:  map[uuid.UUID][]uuid.UUID{},
		windows: map[alerts.MuteTarget][]maintenance.Occurrence{},
		alerts:  map[uuid.UUID]alerts.AlertWithHost{},
		oncall:  map[uuid.UUID]uuid.UUID{},
		gates:   map[uuid.UUID]bool{},
	}
	// The two passes run through the same decide: a caught-up event is
	// re-decided from scratch against this tick's instant, exactly as a
	// fresh one is, and the state it was found in only decides whether the
	// verdict is worth writing (decide's own record).
	b := batches{}
	for _, ev := range slices.Concat(forward, caught) {
		if err := f.decide(ctx, tx, r, b, ev); err != nil {
			return err
		}
	}
	if err := f.enqueue(ctx, tx, orgID, b, now); err != nil {
		return err
	}
	// The second pass (v0.4d, follow_escalate.go): whose chains have a
	// rung nobody has climbed to yet, and whose delay has run out. It
	// shares this tick's transaction and advisory lock (the file's own
	// doc comment on why), and runs after the event pass rather than
	// before it so a pair whose very first delivery happens THIS tick
	// (claimBases, above) is not mistaken this same tick for a chain
	// whose base has been sitting long enough to escalate — its base is
	// `now`, and DueStep never fires a step at its own anchor.
	if err := f.escalatePass(ctx, tx, orgID, routes, now); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit alert follow tick: %w", err)
	}
	return nil
}

// decide resolves one event through four gates, in this order, and records
// the outcome. The order is the decision, not an implementation detail:
//
//  1. ROUTING. No route wants this event, or every route that does names
//     nobody — a channel-less route, or a rotation that resolves to no
//     channel. StateUnrouted, and v0.4b's "reaches nobody" indicator says
//     so. Terminal: nothing about a later instant can change it.
//  2. SUPPRESSION. The alert is muted — snoozed, silenced, or its host is
//     in maintenance — through alerts.Mute's own strict order.
//     StateSuppressed, and the catch-up pass retries it.
//  3. THE WINDOW. Every route that would have told somebody is outside its
//     delivery window. StateDeferred, and the catch-up pass retries it.
//  4. Otherwise it goes out, and StateSent.
//
// Suppression is asked BEFORE the window, and that is the whole of why a
// breakthrough severity cannot cross it: breakthrough is a property of the
// window gate alone (resolution.windowOpen), so an event that never reaches
// gate 3 never gets to use it. A maintenance window silences a crit too —
// that is what a maintenance window is for, and if a severity could cross
// it, maintenance would stop being a promise and become a request
// (TestMaintenanceSilencesEvenABreakthroughSeverity).
//
// The same ordering settles which reason the ledger records when an event
// trips both gates: 'suppressed', never 'deferred'. That the host is in
// maintenance is the first thing an operator needs to know; the time of day
// is the second.
func (f *Follower) decide(ctx context.Context, tx pgx.Tx, r *resolution, b batches, ev PendingEvent) error {
	routed, err := r.route(ctx, ev)
	if err != nil {
		return err
	}
	if len(routed.channels) == 0 && !routed.held {
		return f.record(ctx, tx, r, ev, StateUnrouted)
	}
	muted, err := r.muted(ctx, ev)
	if err != nil {
		return err
	}
	if muted {
		return f.record(ctx, tx, r, ev, StateSuppressed)
	}
	if len(routed.channels) == 0 {
		return f.record(ctx, tx, r, ev, StateDeferred)
	}
	a, err := r.alert(ctx, ev.AlertID)
	if err != nil {
		return err
	}
	b.add(routed.channels, ev.EventID, notify.AlertItem{
		AlertID: ev.AlertID, HostID: ev.HostID, HostName: ev.HostName, ClusterID: clusterRef(ev.ClusterID),
		CheckKey: ev.CheckKey, Item: ev.Item, Metric: ev.Metric, Vantage: ev.Vantage, VantageName: ev.VantageName,
		Severity: string(ev.Severity), Event: string(ev.Kind), At: ev.At,
		NotSeenSince: alerts.NotSeenSince(a), Detail: ev.Detail,
	})
	if err := f.claimBases(ctx, tx, r.orgID, ev.AlertID, routed.routeIDs, r.now); err != nil {
		return err
	}
	return f.record(ctx, tx, r, ev, StateSent)
}

// claimBases writes the escalation chain's position-0 ledger row for
// every route that just delivered ev's alert (v0.4d spec decision 3:
// "the base is observed, not computed" — the alternative, deriving "the
// first moment this route could deliver" from the window's own cron
// expression, would have to search forward across a shut window or a
// lifted suppression and get it wrong across a DST boundary; observing
// the real delivery is correct by construction for all three at once).
//
// Called here, at the one place in the tick that has just confirmed THIS
// event clears every gate and is about to be enqueued — not inside
// enqueue itself, which only sees channels and alert ids once they are
// batched by channel (follow_resolve.go's own routing.routeIDs doc
// comment says why the per-route identity would already be gone by
// then) — and not any earlier, "intended" point such as a route simply
// matching, which a shut window or a mute can still turn into nothing
// being sent at all.
//
// ClaimStep's own ON CONFLICT DO NOTHING (escalate_sql.go) is what makes
// every delivery after a pair's first a no-op, so calling this on every
// 'sent' decision — not only the first one ever made for a pair — is
// exactly right: the base never moves once it exists.
func (f *Follower) claimBases(ctx context.Context, tx pgx.Tx, orgID, alertID uuid.UUID, routeIDs []uuid.UUID, now time.Time) error {
	for _, routeID := range routeIDs {
		if _, err := f.store.ClaimStep(ctx, tx, orgID, alertID, routeID, 0, now); err != nil {
			return fmt.Errorf("claim escalation base for alert %s route %s: %w", alertID, routeID, err)
		}
	}
	return nil
}

// record writes st unless the ledger already says exactly that. Only the
// catch-up pass can hit the second case: the forward pass finds events with
// no ledger row at all, whose PendingEvent.Ledger is empty and therefore
// differs from every state there is.
//
// Skipping the no-op write is not an optimisation. decided_at means "when
// this state became true" — the reading ExpireClosedHeld's own @now already
// takes — so rewriting 'suppressed' over 'suppressed' every minute would
// turn "held since 03:00" into "held since a moment ago" and erase the one
// fact the column carries. What it must NOT skip is a change of reason: an
// event held for a shut window the moment a maintenance window opens over
// it moves from 'deferred' to 'suppressed', which the comparison catches
// because the two differ.
func (f *Follower) record(ctx context.Context, tx pgx.Tx, r *resolution, ev PendingEvent, st LedgerState) error {
	if !writeNeeded(st, ev.Ledger) {
		return nil
	}
	return f.store.RecordDecision(ctx, tx, r.orgID, ev.EventID, st, r.now)
}

// writeNeeded reports whether a verdict of st is worth writing when the
// ledger already holds found.
//
// The second clause is a guard, not a case: StateSent is never skipped,
// whatever the ledger says. It is unreachable today — HeldAlertEvents
// returns only 'suppressed' and 'deferred', so found can never be 'sent'
// — and that is precisely the problem it answers. Without it, the safety
// of this function rests on a WHERE clause in another file: widen that
// clause by one state and an event is enqueued with no ledger write,
// which is 'sent' without the delivery that reports it, in the one place
// the whole feature exists to keep that from happening. Three words here
// make the guarantee local to the code that depends on it
// (TestWriteNeededNeverSkipsSent).
func writeNeeded(st, found LedgerState) bool {
	return st != found || st == StateSent
}

// enqueue hands one message per channel to the outbox — decision 5: a
// channel hears once per tick, with a list of what happened, not once per
// event. The key is built from the batch's own events (batch.key, which
// documents why it must not be built from the clock), so the outbox's own
// (org_id, event_key, channel_id) uniqueness deduplicates a retried tick
// without ever swallowing a different batch.
func (f *Follower) enqueue(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, b batches, now time.Time) error {
	channels := b.channels()
	if len(channels) == 0 {
		return nil
	}
	slug, name, err := f.store.OrgContext(ctx, tx, orgID)
	if err != nil {
		return err
	}
	base := f.publicURL + "/o/" + slug
	for _, ch := range channels {
		items := b[ch].items
		count := len(items)
		for i := range items {
			// The Alerts page filtered to the host, the closest thing the
			// SPA has to a per-alert address (router.tsx's alertsRoute
			// carries `?host=`, there is no /alerts/{id} page).
			items[i].URL = alertURL(base, items[i].HostID, items[i].ClusterID)
		}
		items = capItems(items, MaxBatchItems)
		ev := notify.Event{
			Kind: notify.EventAlertBatch, At: now,
			Org:    notify.OrgRef{ID: orgID, Slug: slug, Name: name},
			Alerts: &notify.AlertBatch{Count: count, Items: items},
			URL:    base + "/alerts",
		}
		if err := f.enq.Enqueue(ctx, tx, orgID, b[ch].key(ch), ev, []uuid.UUID{ch}); err != nil {
			return fmt.Errorf("enqueue alert batch for channel %s: %w", ch, err)
		}
	}
	return nil
}

// capItems bounds one message's item list to limit, dropping closed items
// last (backlog 4.43, owner decision 2026-11-27, every channel kind): the
// closed items first, then the others, each in arrival order, and the kept
// items keep their arrival order in the message. A left-out opened or
// acknowledged item is a line the message's "… and N more" still counts; a
// left-out closed item is a resolve that a channel following alert state
// (PagerDuty resolves the incident it opened) never sees, and that leaves
// an incident open with nobody left to close it. The input is not
// modified.
func capItems(items []notify.AlertItem, limit int) []notify.AlertItem {
	if len(items) <= limit {
		return items
	}
	keep := make([]bool, len(items))
	n := 0
	for _, closed := range []bool{true, false} {
		for i, it := range items {
			if n == limit {
				break
			}
			if !keep[i] && (it.Event == string(alerts.EventClosed)) == closed {
				keep[i] = true
				n++
			}
		}
	}
	out := make([]notify.AlertItem, 0, limit)
	for i, it := range items {
		if keep[i] {
			out = append(out, it)
		}
	}
	return out
}

// tryLock takes orgID's follow lock for the rest of tx. Transaction-scoped
// (pg_try_advisory_xact_lock), not session-scoped like
// schedule.AdvisoryLocker's: the lock's life is exactly this tick's
// transaction, so there is no release path to get wrong and a manager
// that dies mid-tick drops both at once. The key is hashtext over a
// prefixed organization id, the convention sshconf.WithChainLock already
// follows for its own per-organization lock.
func tryLock(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (bool, error) {
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext($1))`,
		followLockKeyPrefix+orgID.String()).Scan(&locked); err != nil {
		return false, fmt.Errorf("acquire alert follow lock: %w", err)
	}
	return locked, nil
}

// clusterRef is an alert's cluster for a notification item, nil when it
// has none.
func clusterRef(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// alertURL is where a notification links: the Alerts page filtered to the
// host, or for a cluster alert without a host the cluster's page, which
// lists its alerts (backlog 3.133a).
func alertURL(base string, hostID uuid.UUID, clusterID *uuid.UUID) string {
	if hostID == uuid.Nil && clusterID != nil {
		return base + "/clusters/" + clusterID.String()
	}
	return base + "/alerts?host=" + hostID.String()
}
