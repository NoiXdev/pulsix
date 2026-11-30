// This file is the vocabulary Reconcile (reconcile.go) and its executor
// (Task 5) share: the alert as this package sees it, its subject, and the
// actions Reconcile can decide on. Nothing here does anything — Reconcile
// is the only function that turns a tick's states into decisions, and the
// store is the only thing that turns decisions into rows.
//
// The string literals below are not arbitrary: they are exactly the CHECK
// literals migration 00049 put on the alerts table (scope, closed_reason,
// and severity/peak_severity/acknowledged_severity, which the CHECK there
// forbids ever being "ok"), because Task 5 marshals these Go values
// straight into those columns.
package alerts

import (
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// Scope is whether an alert is about one tuple or a host's whole roll-up
// (design decision 4: unknown opens one alert, at the host). The two
// literals match the alerts table's own CHECK on the scope column.
type Scope string

const (
	ScopeTuple Scope = "tuple"
	ScopeHost  Scope = "host"
)

// Subject is what one alert is about — the same thing the database's
// alerts_one_open_per_subject partial unique index is keyed on. A
// host-scope Subject carries CheckKey, Item and Metric all empty,
// mirroring the subject CHECK migration 00049 puts on the alerts table.
//
// ClusterID (backlog 3.133a, migration 00141) is set on a subject the
// cluster pass manages (cluster.go): a cluster alert, whose HostID is
// uuid.Nil, or a node's "member offline" alert, which keeps the offline
// node's HostID. It is uuid.Nil on every other alert, whose lifecycle is
// the host's own Reconcile.
//
// Vantage (backlog 3.77, migration 00148) is the vantage point a
// per-vantage rule judged — "manager" or an agent's host id, rules.Tuple's
// own — and "" on every other alert.
type Subject struct {
	HostID                 uuid.UUID
	ClusterID              uuid.UUID
	Scope                  Scope
	CheckKey, Item, Metric string
	Vantage                string
}

// Merged reports whether the cluster pass manages the subject.
func (s Subject) Merged() bool { return s.ClusterID != uuid.Nil }

// CloseReason is why an alert closed. The literals match the alerts
// table's own CHECK on closed_reason (00049's two, widened by 00085), and
// TestCloseReasonsMatchTheSchema holds them to it.
type CloseReason string

const (
	Resolved CloseReason = "resolved"
	Stale    CloseReason = "stale"
	// Forgotten closes an alert whose item was forgotten (backlog 3.12b):
	// it stopped reporting and its current values and rule state were
	// removed. Not "resolved" — nothing says the problem was fixed — and
	// not "stale", which is the sweep's "data stopped". Notification
	// routes treat it like any other close: the same 'closed' event.
	Forgotten CloseReason = "forgotten"
)

// Alert is one durable episode (design decision 1): opened once, closed
// once, its current and peak severity tracked while it is open, with its
// own acknowledgement and snooze state layered on top. Reconcile only
// reads these to decide what must change about them — it never
// constructs or mutates one itself; that is the store's job (Task 5).
type Alert struct {
	ID      uuid.UUID
	OrgID   uuid.UUID
	Subject Subject

	OpenedAt       time.Time
	Severity, Peak rules.State
	// SeverityChangedAt is v0.4d's own addition (migration 00058): the
	// moment the severity column last moved, rise or fall alike.
	// severity_raised (alert_events) only ever fires on a rise — "the
	// column moves, the history does not gain noise" (store_sql.go's own
	// raiseSeverity comment) — so this is the only trace a FALLING severity
	// leaves anywhere.
	//
	// Deliberately NOT an escalation anchor, after a round of review got
	// this wrong once already: internal/alertroutes' escalatePass does not
	// fold this into a chain's LastUrgentAt (escalate_sql.go's own doc
	// comment has the full reasoning). This column moves on every severity
	// write, including one that never leaves a route's own severity set
	// (crit down to warn on a {warn, crit} route still moves it) — folding
	// it in restarted a chain's next delay on every such wobble, which can
	// stall a chain oscillating inside the set forever rather than merely
	// firing it a few minutes early. The column itself is still honest and
	// worth keeping (a real "when did severity last change" fact other
	// code may want), it just is not what escalation measures a pause's
	// end by.
	SeverityChangedAt time.Time

	ClosedAt     *time.Time
	ClosedReason CloseReason

	AckAt       *time.Time
	AckBy       *uuid.UUID
	AckSeverity rules.State // "" when unacknowledged
	AckNote     string

	SnoozedUntil      *time.Time
	SnoozeUntilChange bool

	WasFlapping bool

	// Detail is why the alert fired, as last captured (backlog 3.13b): set
	// by an opening or a severity change of a tuple alert, through Apply's
	// DetailSource; "" when there was nothing to say.
	Detail string

	// ContinuesAlertID names the episode this one continues (backlog
	// 4.39, migration 00120): set when the alert opened within an hour of
	// its subject's previous episode closing stale and took over that
	// episode's acknowledgement or snooze (Adoption); nil otherwise.
	ContinuesAlertID *uuid.UUID

	// UnreportedSince is when the cluster pass first found no node
	// reporting a merged subject (backlog 3.133a): nil while somebody
	// reports it, and on every host alert.
	UnreportedSince *time.Time
}

// AlertWithHost pairs an Alert with its host's name — Get and List's own
// read shape, not the lifecycle's: Reconcile/Execute (Apply, the per-tick
// path) never need a host's name and keep passing bare Alert values
// around, so this stays out of Alert itself rather than growing every
// internal caller an unused field. The store's GetAlert/ListAlerts join
// hosts for exactly this (store_sql.go's own doc comment on why the join
// names org_id); Service.Get/List unwrap it onto View/Detail's own
// HostName field.
type AlertWithHost struct {
	Alert
	HostName string
	// ClusterName is the name of the alert's cluster (Subject.ClusterID),
	// "" on a host alert (backlog 3.133a).
	ClusterName string
	// VantageName is the name of the vantage point a per-vantage alert is
	// about (Subject.Vantage, backlog 3.77): the probing agent's host name,
	// read now; "" for the manager and on every other alert.
	VantageName string
	// StandaloneHostID is the node's host when the alert's cluster is a
	// standalone node, uuid.Nil otherwise (read by GetAlert only): routes
	// route such a cluster alert by that host (3.133a fix round 1, M5).
	StandaloneHostID uuid.UUID
	// AgentLastContact is the host's agent's last contact as read now
	// (last_seen, or its registration when it has not touched since),
	// zero for a host without an agent. Read for NotSeenSince — the
	// absent warning stores no date of its own (backlog 3.57).
	AgentLastContact time.Time
}

// AckCovers reports whether a's acknowledgement still covers its current
// severity (design decision 2): severity <= acknowledged_severity, the
// comparison the alert list's acknowledged filter makes (queries/
// alerts.sql). An acknowledgement a rise has voided clears
// acknowledged_severity but leaves acknowledged_at, so AckAt alone says
// only that the alert was acknowledged once. An empty AckSeverity is
// never acknowledged. The escalation chain (alertroutes) and the personal
// notifications (personalnotify) both decide by this.
func AckCovers(a Alert) bool {
	return a.AckSeverity != "" && rules.StateRank(a.Severity) <= rules.StateRank(a.AckSeverity)
}

// IsAbsentWarning reports whether a is a client's absent warning (backlog
// 3.57): the host-scope alert at severity warn. The host-scope subject is
// otherwise only ever unknown (Reconcile's hostAction), so severity is
// the whole discriminator; no column marks it.
func IsAbsentWarning(a Alert) bool {
	return a.Subject.Scope == ScopeHost && a.Severity == rules.StateWarn
}

// NotSeenSince is the "not seen since …" moment of an open absent
// warning: its host's agent's last contact. Nil for every other alert,
// for a host without an agent, and for a closed warning — by then the
// agent's last contact has moved on (the client came back), so it no
// longer says when the client went away.
func NotSeenSince(a AlertWithHost) *time.Time {
	if !IsAbsentWarning(a.Alert) || a.ClosedAt != nil || a.AgentLastContact.IsZero() {
		return nil
	}
	at := a.AgentLastContact
	return &at
}

// ActionKind is what Reconcile decided must happen to one alert.
type ActionKind string

const (
	ActionOpen     ActionKind = "open"
	ActionSeverity ActionKind = "severity"
	ActionFlapped  ActionKind = "flapped"
	ActionClose    ActionKind = "close"
)

// Action is one line of Reconcile's verdict. Subject identifies the new
// alert for ActionOpen, the only kind with nothing else to identify it by
// yet; every other kind instead carries AlertID, naming an Alert already
// passed to Reconcile in its open slice. VoidsAck, ClearsSnoozeUntilChange
// and Reason each apply to exactly one kind, named in their own comments.
type Action struct {
	Kind    ActionKind
	Subject Subject   // ActionOpen only
	AlertID uuid.UUID // every kind except ActionOpen

	At       time.Time
	Severity rules.State // ActionOpen, ActionSeverity

	VoidsAck                bool // ActionSeverity only: the rise outran the acknowledgement
	ClearsSnoozeUntilChange bool // ActionSeverity only: a severity change ends an unbounded snooze

	Reason CloseReason // ActionClose only

	// Flapping (ActionOpen of a merged subject only, backlog 3.133a) is
	// whether any reporter flaps: the new alert's was_flapping. A host
	// alert's comes from its own check_states row instead (InsertAlert).
	Flapping bool

	// Detail is why the subject fired (ActionOpen, ActionSeverity only),
	// filled by Service.Apply through its DetailSource after Reconcile —
	// which never sets it, staying pure — and written by Execute to the
	// alert and to the action's events.
	Detail string
	// KeepDetail (ActionSeverity only) says the detail capture failed:
	// the alert keeps the detail it had instead of taking Detail, which is
	// then empty, and the change's events carry none.
	KeepDetail bool

	// Adopt (ActionOpen only, backlog 4.39) is what the new episode takes
	// over from its subject's previous one; nil for a plain opening.
	// Reconcile's adoption decides it, Execute writes it in the opening's
	// own INSERT.
	Adopt *Adoption
}

// Adoption is what a re-opened tuple alert takes over from the episode
// its subject closed `stale` within the last hour (backlog 4.39,
// reconcile.go's adoption has the rules): the acknowledgement, the
// snooze, or both, and which episode they came from. Peak is never
// adopted; the new episode's peak starts at its own opening severity.
type Adoption struct {
	// From is the previous episode's id: the new alert's
	// ContinuesAlertID.
	From uuid.UUID

	// The acknowledgement, copied as it stood on the previous episode;
	// AckSeverity "" when none is adopted (the other three are then
	// zero too).
	AckAt       *time.Time
	AckBy       *uuid.UUID
	AckSeverity rules.State
	AckNote     string

	// The snooze: a timed one still running (SnoozedUntil), or one
	// until the severity changes (SnoozeUntilChange); neither when none
	// is adopted.
	SnoozedUntil      *time.Time
	SnoozeUntilChange bool
}

// Ack reports whether the adoption carries an acknowledgement.
func (a Adoption) Ack() bool { return a.AckSeverity != "" }

// Snooze reports whether the adoption carries a snooze.
func (a Adoption) Snooze() bool { return a.SnoozedUntil != nil || a.SnoozeUntilChange }

// EventKind is one row of alert_events.kind. The eight constants below
// are exactly the CHECK list migration 00056 widened 00049's original
// seven to (v0.4d adds 'escalated'), and EventKindsMatchTheSchema pins
// them to it: a Go copy of a database enum with no compiler link between
// them is how internal/api's fleetStateRank drifted from rules.StateRank,
// which that function's own doc comment records. internal/alertroutes
// needs these names; the type lives here, with the table it describes.
type EventKind string

const (
	EventOpened         EventKind = "opened"
	EventSeverityRaised EventKind = "severity_raised"
	EventAcknowledged   EventKind = "acknowledged"
	EventAckVoided      EventKind = "ack_voided"
	EventSnoozed        EventKind = "snoozed"
	EventUnsnoozed      EventKind = "unsnoozed"
	EventClosed         EventKind = "closed"
	// EventEscalated is alertroutes' own write (follow_escalate.go, v0.4d):
	// one escalation chain's rung firing, payload {position, channels}.
	// Listed here, not in alertroutes, for the same reason the other seven
	// are: ParseEventKind and EventKindsMatchTheSchema both live beside
	// this list, and a second copy of either for one more kind is the
	// drift this type exists to prevent.
	EventEscalated EventKind = "escalated"
)

// EventKinds lists every kind, in the schema's own order.
func EventKinds() []EventKind {
	return []EventKind{
		EventOpened, EventSeverityRaised, EventAcknowledged,
		EventAckVoided, EventSnoozed, EventUnsnoozed, EventClosed, EventEscalated,
	}
}

// ParseEventKind accepts exactly the eight kind names EventKinds() lists.
func ParseEventKind(s string) (EventKind, bool) {
	for _, k := range EventKinds() {
		if string(k) == s {
			return k, true
		}
	}
	return "", false
}
