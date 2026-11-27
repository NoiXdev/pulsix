// Service is the package's own front door: the lifecycle sink
// internal/rules.AlertSink asks for (Apply, Sweep), plus the three
// operator verbs the design doc's "Suppression" section adds —
// Acknowledge, Snooze and their reversals — and the two reads, List and
// Get, that serve them back. It composes pieces every earlier task in
// this milestone already built: Reconcile (reconcile.go, pure), Mute
// (mute.go, pure) and Store (store_sql.go, the only thing that touches a
// database). Service adds no lifecycle decision of its own — Apply is
// exactly OpenForHost, then Reconcile, then Execute, on the caller's own
// tx.
package alerts

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/paging"
	"github.com/noixdev/pulsix/internal/rules"
)

// View is one alert as the list shows it: the row itself plus whether it
// is currently muted (decision 3's own reason View carries a Suppression
// at all — "the list must be able to label 'in maintenance'"). In v0.4a
// Suppression has no effect beyond this label; nothing is notified yet.
//
// HostName comes along with the row from the store's own join (ListAlerts'
// SQL, store_sql.go) rather than a second lookup here: the GUI's own front
// door is "which machine is this", and resolving it per-row from a
// paginated hosts list client-side cannot answer that for an arbitrary
// alert without fetching every page — the same reasoning fleet's own
// FleetHostDTO already settled by having its one endpoint return names
// directly instead of ids to resolve.
type View struct {
	Alert
	HostName string
	// ClusterName is the alert's cluster's name (backlog 3.133a), "" on a
	// host alert.
	ClusterName string
	Suppression Suppression
	// NotSeenSince is NotSeenSince's answer for this alert: set on an
	// open absent warning only (backlog 3.57).
	NotSeenSince *time.Time
}

// Detail is View plus the alert's own timeline (timeline.go's
// mergeTimeline) and its notification hold — what Get returns.
type Detail struct {
	// Embedded, not three fields restated (backlog 4.27): a Detail IS a
	// View with a timeline, and re-declaring Alert, HostName and
	// Suppression meant a field added to View silently missed Detail
	// until someone remembered to add it twice. Promotion keeps every
	// existing reader working — d.Alert, d.HostName and d.Suppression
	// read exactly as before.
	View
	Timeline []TimelineEntry
	// NotificationHold answers "why did nothing arrive" (v0.4c Task 11):
	// "" when nothing is held, "deferred" when every route that wants this
	// alert is outside its delivery window, "suppressed" when the host is
	// in maintenance — ledger's own precedence when an alert's events
	// carry both (NotifyLedger's own doc comment). It is read from
	// internal/alertroutes' ledger, not from anything on Alert itself:
	// the lifecycle (this package) decides whether an alert is open,
	// acknowledged or snoozed, but has no opinion of its own on whether a
	// notification about it was ever sent — that fact belongs entirely to
	// the follower and its ledger, a different package, which is exactly
	// why this is a value fetched through an interface rather than a
	// field this package could ever compute itself.
	NotificationHold string
	// Reporters is "which nodes reported what" for a merged alert (backlog
	// 3.133a, plan R8): every node's current state of its item and metric,
	// read now. Nil for a host alert.
	Reporters []Reporter
}

// NotifyLedger is the one read this package needs from internal/alertroutes'
// ledger (migration 00052/00054's alert_notify_state, the follower's own
// decisions) to answer Detail.NotificationHold. Declared here rather than
// this package depending on alertroutes directly — alertroutes already
// depends on this package (its Match reads alerts.EventKind), so the
// reverse import would be a cycle, and even without that, Service needs
// exactly this one method, not alertroutes.Store's whole surface. The
// concrete *alertroutes.Store satisfies it without changes; SetNotifyLedger
// below is where app wiring hands it over, the same
// declared-next-to-the-service shape every Store in this codebase takes
// (CLAUDE.md's own "Services depend on interfaces declared next to the
// service").
type NotifyLedger interface {
	NotifyStatusForAlert(ctx context.Context, orgID, alertID uuid.UUID) (string, error)
}

// Service composes Store, Reconcile and Mute. It carries a clock because,
// unlike Apply and Sweep — each driven by a `now` its own caller already
// has (the evaluation's own in.At, the ticker's own tick) — the operator
// actions have none of their own: Acknowledge and Snooze both stamp an
// instant nothing else supplies, Snooze compares `until` against it to
// reject the past, and Get needs it as the open end of a still-open
// alert's own timeline window.
type Service struct {
	store  Store
	clock  func() time.Time
	ledger NotifyLedger
	// details and log are SetDetailSource's (detail.go): nil captures no
	// alert detail.
	details DetailSource
	log     *slog.Logger
}

// SetNotifyLedger wires the ledger port Get reads Detail.NotificationHold
// through (post-construction, the same shape schedules.Service.SetMaintenance
// and agents.Service.SetRevokeHook already take for a dependency built
// after the service itself, or simply optional in a test): nil — the zero
// value, and every Service a test builds with NewService alone — leaves
// Get reporting "" for every alert rather than erroring, which is the
// right default for the many tests of this package that have nothing to
// do with notification routing at all.
func (s *Service) SetNotifyLedger(l NotifyLedger) { s.ledger = l }

// NewService wires store and clock. clock is a required positional
// argument, not an Option — the same ruling internal/maintenance's
// GroupHosts got (its own doc comment says why): every timestamp this
// Service stamps or compares against comes from here, never an ad hoc
// time.Now, so a test can pin it exactly.
func NewService(store Store, clock func() time.Time) *Service {
	return &Service{store: store, clock: clock}
}

// Apply is the lifecycle's whole composition for one host's evaluation:
// OpenForHost loads what is already open, Reconcile (pure) decides what
// must change — again with what RecentlyClosedForHost says closed within
// the last hour when a tuple alert opens, since a re-opening may continue
// it (backlog 4.39) — captureDetails (detail.go) says why an alert opens
// or moves, Execute carries it out — all on tx, the evaluator's own per-host
// transaction (store_sql.go's own doc comment on why). It adds no decision
// of its own, and does nothing at all when Reconcile returns no actions.
//
// A cluster node's evaluation (backlog 3.133a) is split first: the tuples
// that belong to its cluster leave the host's own Reconcile (splitMerged),
// and the cluster pass (applyCluster) decides them across every node.
func (s *Service) Apply(ctx context.Context, tx pgx.Tx, in rules.AlertInput) error {
	cs, clustered := s.store.(ClusterStore)
	var node NodeContext
	var keys []string
	if clustered && !in.Frozen {
		var err error
		if node, err = cs.NodeContext(ctx, tx, in.OrgID, in.HostID); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
		in, keys = splitMerged(in, node)
	}
	if err := s.applyHost(ctx, tx, in); err != nil {
		return err
	}
	if !node.IsNode() {
		return nil
	}
	return s.applyCluster(ctx, tx, cs, in.OrgID, node.ClusterID, keys, in.At)
}

// applyCluster is the cluster pass for the evaluated node's cluster: load
// under the cluster's lock, ReconcileCluster, execute, mark.
func (s *Service) applyCluster(ctx context.Context, tx pgx.Tx, cs ClusterStore, orgID, clusterID uuid.UUID, keys []string, at time.Time) error {
	cin, err := cs.LoadClusterPass(ctx, tx, orgID, clusterID, keys)
	if err != nil {
		return fmt.Errorf("apply: cluster pass: %w", err)
	}
	cin.At = at
	v := ReconcileCluster(cin)
	if len(v.Actions) > 0 {
		if err := s.store.Execute(ctx, tx, orgID, v.Actions); err != nil {
			return fmt.Errorf("apply: execute cluster actions: %w", err)
		}
	}
	if err := cs.MarkUnreported(ctx, tx, orgID, v.Unreported); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// applyHost is the host's own lifecycle: OpenForHost, Reconcile, Execute.
func (s *Service) applyHost(ctx context.Context, tx pgx.Tx, in rules.AlertInput) error {
	open, err := s.store.OpenForHost(ctx, tx, in.OrgID, in.HostID)
	if err != nil {
		return fmt.Errorf("apply: load open alerts: %w", err)
	}
	actions := Reconcile(in, open, nil)
	if opensTuple(actions) {
		// Only an opening can continue a closed episode, and almost no
		// evaluation opens one: the episodes are read only then, and
		// Reconcile — pure, so the second run differs only by the
		// adoptions — decides again with them.
		closed, err := s.store.RecentlyClosedForHost(ctx, tx, in.OrgID, in.HostID, reopenAdoptSince(in.At))
		if err != nil {
			return fmt.Errorf("apply: load recently closed alerts: %w", err)
		}
		actions = Reconcile(in, open, closed)
	}
	if len(actions) == 0 {
		return nil
	}
	s.captureDetails(ctx, tx, in.OrgID, open, actions)
	if err := s.store.Execute(ctx, tx, in.OrgID, actions); err != nil {
		return fmt.Errorf("apply: execute actions: %w", err)
	}
	return nil
}

// Sweep closes every alert whose subject has stopped reporting altogether
// (design doc "The sweep"). Its signature matches
// internal/rules.AlertSink's own Sweep exactly — Store.Sweep's own count
// is for store_sql_test.go's own assertions, not for this sink interface,
// which has no use for it.
func (s *Service) Sweep(ctx context.Context, now time.Time) error {
	_, err := s.store.Sweep(ctx, now)
	return err
}

// CloseForgotten closes every open alert on one item — (hostID, checkKey,
// item), all of its metrics — with reason Forgotten, on the caller's tx:
// the forget's own (backlog 3.12b), which deletes the item's current
// values and rule state in the same transaction. Each closed alert gets
// the same 'closed' event Apply and Sweep write, so notification routes
// treat it exactly as a resolve. It reports how many it closed; zero is
// not an error (an item with no open alert is the common case).
func (s *Service) CloseForgotten(ctx context.Context, tx pgx.Tx, orgID, hostID uuid.UUID, checkKey, item string, now time.Time) (int, error) {
	n, err := s.store.CloseForgotten(ctx, tx, orgID, hostID, checkKey, item, now)
	if err != nil {
		return 0, fmt.Errorf("close forgotten %s/%q on host %s: %w", checkKey, item, hostID, err)
	}
	return n, nil
}

// CloseForgottenMetric is CloseForgotten for one metric of the item
// (backlog 3.88): the metric expiry and the host page's metric-level
// Forget close that metric's open alert, on the forget's own tx, and
// leave the item's other metrics alone.
func (s *Service) CloseForgottenMetric(ctx context.Context, tx pgx.Tx, orgID, hostID uuid.UUID, checkKey, item, metric string, now time.Time) (int, error) {
	n, err := s.store.CloseForgottenMetric(ctx, tx, orgID, hostID, checkKey, item, metric, now)
	if err != nil {
		return 0, fmt.Errorf("close forgotten %s/%q/%s on host %s: %w", checkKey, item, metric, hostID, err)
	}
	return n, nil
}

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
		out = append(out, View{Alert: a.Alert, HostName: a.HostName, ClusterName: a.ClusterName, Suppression: sup, NotSeenSince: NotSeenSince(a)})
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
		out = append(out, View{Alert: a.Alert, HostName: a.HostName, ClusterName: a.ClusterName, Suppression: sup, NotSeenSince: NotSeenSince(a)})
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

// mutedHostlessAlertIDs is mutedHostIDs for the open cluster alerts without
// a host (backlog 3.133a): their windows depend on the alert itself (its
// cluster, its guest's node), so each is decided on its own. None for a
// host filter (a host-less alert never matches it), for closed alerts, or
// on a store without the cluster port.
func (s *Service) mutedHostlessAlertIDs(ctx context.Context, orgID uuid.UUID, f Filter, now time.Time, cache map[MuteTarget][]maintenance.Occurrence) ([]uuid.UUID, error) {
	muted := []uuid.UUID{}
	cs, ok := s.store.(ClusterStore)
	if !ok || f.HostID != nil || (f.Open != nil && !*f.Open) {
		return muted, nil
	}
	open, err := cs.OpenHostlessAlerts(ctx, orgID)
	if err != nil {
		return nil, err
	}
	for _, a := range open {
		sup, err := s.suppression(ctx, orgID, a, now, cache)
		if err != nil {
			return nil, err
		}
		if sup.Muted && (sup.Reason == MuteMaintenance || sup.Reason == MuteSilence) {
			muted = append(muted, a.ID)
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
		View:     View{Alert: a.Alert, HostName: a.HostName, ClusterName: a.ClusterName, Suppression: sup, NotSeenSince: NotSeenSince(a)},
		Timeline: mergeTimeline(events, changes), NotificationHold: hold, Reporters: reporters,
	}, nil
}

// invalidf builds an ErrInvalidInput failure carrying a message an
// operator can act on — the same helper internal/items.Service's own
// invalidf is.
func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, args...))
}

// Acknowledge records that actor knows about alert id. The row's own
// *current* severity is what gets stored (decision 2: "stored... which
// makes 'does the ack still cover this' a comparison rather than a second
// state to maintain" — migration 00049's own words) — Store.Acknowledge
// reads it itself, inside the same statement that writes it, rather than
// this method passing along what GetAlert saw a moment ago: that value is
// already stale the instant this function has it, and a concurrent
// severity rise in the gap would otherwise land as a silent, understated
// acknowledgement, exactly what decision 2 exists to prevent (review
// finding, Important). GetAlert is still needed here, for ErrNotFound and
// the closed check below — just not for the severity. It is not a mute:
// Suppression is untouched, only Mute decides that. A closed alert cannot
// be acknowledged — there is nothing left to escalate stopping an
// acknowledgement would prevent.
func (s *Service) Acknowledge(ctx context.Context, orgID, id, actor uuid.UUID, note string) error {
	a, err := s.store.GetAlert(ctx, orgID, id)
	if err != nil {
		return err
	}
	if a.ClosedAt != nil {
		return invalidf("cannot acknowledge a closed alert")
	}
	return s.store.Acknowledge(ctx, orgID, id, actor, note, s.clock())
}

// Unacknowledge clears alert id's acknowledgement. There is no
// 'unacknowledged' alert_events kind (migration 00049's own CHECK) —
// unacknowledging writes no event, the same way ActionFlapped's own latch
// writes none (store_sql.go's Execute: "the one action kind ... with no
// event to match").
func (s *Service) Unacknowledge(ctx context.Context, orgID, id, actor uuid.UUID) error {
	return s.store.Unacknowledge(ctx, orgID, id, actor, s.clock())
}

// Snooze mutes alert id until an instant or until its severity next
// changes — never both, and never neither (design doc "Suppression":
// snooze "hangs off one open alert and can end 'when the state
// changes'" — it is always one or the other; huma cannot express "exactly
// one of" at the transport layer, so this is where that rule has to live,
// review finding, Important: until == nil && !untilChange used to reach
// the store as a silent unsnooze, reported back as success with a
// 'snoozed' event in the audit trail for an alert that was not, in fact,
// snoozed) — and never an instant already in the past, which could never
// un-mute anything.
func (s *Service) Snooze(ctx context.Context, orgID, id, actor uuid.UUID, until *time.Time, untilChange bool) error {
	if until != nil && untilChange {
		return invalidf("until and untilChange are mutually exclusive")
	}
	if until == nil && !untilChange {
		return invalidf("snooze requires either until or untilChange")
	}
	now := s.clock()
	if until != nil && until.Before(now) {
		return invalidf("until is already in the past")
	}
	return s.store.Snooze(ctx, orgID, id, actor, until, untilChange, now)
}

// Unsnooze clears alert id's snooze, bounded or unbounded.
func (s *Service) Unsnooze(ctx context.Context, orgID, id, actor uuid.UUID) error {
	return s.store.Unsnooze(ctx, orgID, id, actor, s.clock())
}
