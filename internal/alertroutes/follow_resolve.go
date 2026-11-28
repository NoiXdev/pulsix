// One tick's working state, split out of follow.go so that file stays
// about the tick itself: what each channel is to be told (batches), and
// the per-tick resolution context the decisions are made in
// (resolution). Both live exactly as long as one Tick call.
package alertroutes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/rules"
)

// batch is one channel's share of a tick: the items the message lists,
// and the ids of the events those items were decided from. The event ids
// are what the message's idempotency key is built from (key), so they are
// kept beside the items rather than derived from them — notify.AlertItem
// names an alert, not the event that moved it.
type batch struct {
	items  []notify.AlertItem
	events []uuid.UUID
}

// batches is one tick's messages, keyed by channel id.
type batches map[uuid.UUID]*batch

// add appends one decided event to every channel's bucket. Each bucket
// keeps its own copy of the item, so enqueue can fill in a per-message
// URL without the copies aliasing.
func (b batches) add(channels []uuid.UUID, eventID uuid.UUID, item notify.AlertItem) {
	for _, ch := range channels {
		cur := b[ch]
		if cur == nil {
			cur = &batch{}
			b[ch] = cur
		}
		cur.items = append(cur.items, item)
		cur.events = append(cur.events, eventID)
	}
}

// key is the message's idempotency key: the channel, and a hash over the
// sorted ids of exactly the events this message reports.
//
// Derived from the content, never from the clock. A key of the form
// alert.batch:<channel>:<tick second> collides across two ticks inside
// the same wall-clock second — two managers on their own 60 s tickers,
// phased under a second apart, with the second tick picking up events
// that committed after the first had read its working set. The outbox's
// own INSERT ... ON CONFLICT (org_id, event_key, channel_id) DO NOTHING
// would then drop that second batch with no row and NO ERROR, while its
// events commit as 'sent' in the same transaction — and the forward
// pass's anti-join never looks at a decided event again, so nobody would
// ever be told. The per-organization advisory lock does not help: those
// two ticks are sequential, not concurrent
// (TestBatchKeyIsDerivedFromItsEventsNotTheClock).
//
// Content-derived gives both halves of what the key is for: the same
// events for the same channel always hash the same, so a retried tick
// still deduplicates, and any different set of events necessarily hashes
// differently. The ids are sorted before hashing — by their raw bytes,
// the same discipline Channels (match.go) applies — so Go's map
// iteration order can never leak into a key.
func (c *batch) key(channel uuid.UUID) string {
	ids := slices.Clone(c.events)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	h := sha256.New()
	for _, id := range ids {
		h.Write(id[:])
	}
	// 16 bytes of SHA-256: far more than enough to keep two different
	// event sets apart, and short enough to stay readable in the
	// delivery log.
	return fmt.Sprintf("alert.batch:%s:%s", channel, hex.EncodeToString(h.Sum(nil)[:16]))
}

// channels lists the channels with something to say, sorted by their raw
// bytes so one tick's enqueues run in a reproducible order whatever the
// map's iteration order was — the same sort Channels (match.go) applies
// for the same reason.
func (b batches) channels() []uuid.UUID {
	out := make([]uuid.UUID, 0, len(b))
	for ch, bk := range b {
		if len(bk.items) > 0 {
			out = append(out, ch)
		}
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// resolution is one tick's resolution context: the enabled routes, the
// instant every decision is made against, and the per-tick caches that
// keep a batch from asking the same question once per event. The caches
// are safe precisely because `now` is pinned for the whole tick — the
// same argument alerts.Service.suppression's own windows cache rests on,
// and the same reason a rotation's answer is cached per rotation id
// rather than per event.
//
// tx is the tick's own transaction, carried here because resolving a
// rotation is a read (oncall.Store.Resolve) and every read a tick makes
// belongs to the one transaction its decisions commit with — follow.go's
// own file comment on why that is not negotiable.
type resolution struct {
	f       *Follower
	tx      pgx.Tx
	orgID   uuid.UUID
	now     time.Time
	routes  []Route
	groups  map[uuid.UUID][]uuid.UUID
	windows map[alerts.MuteTarget][]maintenance.Occurrence
	alerts  map[uuid.UUID]alerts.AlertWithHost
	oncall  map[uuid.UUID]uuid.UUID
	gates   map[uuid.UUID]bool
}

// routing is one event's resolved audience, already past the window gate:
// the channels to tell now, and whether some route that WOULD have told
// somebody was shut at this instant.
//
// held is what separates "nobody is configured for this" from "somebody is
// configured but not right now", which are the same empty channel list and
// two completely different ledger states — StateUnrouted is terminal and
// StateDeferred is retried. A route whose window is shut but which resolves
// to no channel at all does NOT set held: deferring an event that reaches
// nobody even when the window opens would park it in the catch-up pass for
// the life of the alert, waiting on a gate that was never the problem.
type routing struct {
	channels []uuid.UUID
	held     bool
	// routeIDs is every route that contributed to channels above — the
	// routes that are open (not held) and resolve to at least one channel
	// for this event. decide (follow.go) uses it to claim each route's
	// escalation base the instant an event actually goes out through it
	// (v0.4d spec decision 3): channels itself is already a union
	// (Channels, below) that has thrown the per-route identity away, and
	// by the time enqueue runs that identity is gone for good — batches is
	// keyed by channel, never by route — so this is the last point in the
	// tick that still knows which routes delivered.
	routeIDs []uuid.UUID
}

// hostGroupsFor resolves and caches hostID's monitoring groups for the
// rest of this resolution's life. Factored out of route below so
// escalatePass's own dueStep (follow_escalate.go, v0.4d) can ask the
// identical question — whether a route's scope still covers an alert's
// host — through the same cache rather than a second, uncoordinated
// GroupsForHost call per chain: the answer depends only on the host and on
// nothing that changes mid-tick, the same argument this file's own
// resolution doc comment already makes for the rotation and window caches.
func (r *resolution) hostGroupsFor(ctx context.Context, hostID uuid.UUID) ([]uuid.UUID, error) {
	if hostID == uuid.Nil {
		return nil, nil // a cluster alert without a host is in no group
	}
	hostGroups, ok := r.groups[hostID]
	if !ok {
		var err error
		hostGroups, err = r.f.groups.GroupsForHost(ctx, r.orgID, hostID)
		if err != nil {
			return nil, fmt.Errorf("groups for host %s: %w", hostID, err)
		}
		r.groups[hostID] = hostGroups
	}
	return hostGroups, nil
}

// route resolves one event to the channels that may hear it at this
// instant. Routes add up (Scope's own doc comment), and each one carries
// its own window, so the gate is applied per route and the survivors are
// unioned — NOT the other way round. Two routes with complementary
// windows are the design's own answer to "page the day shift on weekdays
// and the night shift otherwise" (spec, "What this is not"), and a gate
// applied to the union would hold a Saturday alert until Monday so the
// weekday route could have it too, which is a stale page nobody can act on.
func (r *resolution) route(ctx context.Context, ev PendingEvent) (routing, error) {
	host := routeHost(ev.HostID, ev.StandaloneHostID)
	hostGroups, err := r.hostGroupsFor(ctx, host)
	if err != nil {
		return routing{}, err
	}
	subject := Subject{HostID: host, ClusterID: ev.ClusterID, Severity: ev.Severity, Event: ev.Kind}
	var told Told
	if tellsTheTold(ev.Kind) {
		// The routes that delivered about this alert are owed its resolve
		// and its acknowledgements whatever its severity is now (match.go's
		// owesTheTold), and so are their escalation steps that fired
		// (audienceOf). Read on the tick's transaction, like every other
		// read of a tick.
		if told, err = r.f.store.Told(ctx, r.tx, r.orgID, ev.AlertID); err != nil {
			return routing{}, err
		}
		subject.Told = told.Routes()
	}
	matched := MatchRoutes(subject, hostGroups, r.routes)

	var open []Route
	var held bool
	for _, rt := range matched {
		owed := owesTheTold(rt, subject)
		var chans []uuid.UUID
		if owed {
			chans = r.audienceOf(ctx, rt, told[rt.ID].Fired)
		} else {
			chans = r.channelsOf(ctx, rt)
		}
		if len(chans) == 0 {
			continue
		}
		breaks := []rules.State{ev.Severity}
		if owed {
			// A resolve or an acknowledgement crosses a shut window
			// wherever the page could have: judged at the live severity
			// alone, a crit page that broke through at 03:00 and eased to
			// warn before it closed would be held, and a held event of a
			// closed alert is never offered again — it would expire unsent
			// (backlog 2.144); an acknowledgement held until morning tells
			// the others too late to matter (2.145). The alert's peak is
			// the highest severity it can have paged at.
			a, err := r.alert(ctx, ev.AlertID)
			if err != nil {
				return routing{}, err
			}
			breaks = append(breaks, a.Peak)
		}
		// A route whose escalation step woke somebody about this alert
		// (Told's Woke: a fired step that reached a channel) owes them the
		// resolve and the acknowledgements at once: the step fired through
		// the shut window (dueStep has no window gate), and a held event of
		// an alert that closed is retired unsent, so the person woken at
		// 18:10 would never hear that it ended (backlog 2.147, owner
		// decision 2026-11-28). The window is the only gate this lifts;
		// the mute gate was asked before (decide). A route whose ladder
		// never woke anybody keeps the gate below. An event held before
		// the step fired is re-decided by the next tick's catch-up pass
		// and goes out then.
		woken := owed && told[rt.ID].Woke
		if !woken && !r.windowOpen(ctx, rt, breaks...) {
			// Debug, because this is ordinary operation and on a tick where
			// nothing is shut there is nothing to say. It is said at all
			// because of the asymmetric case: when ANOTHER route delivers,
			// the event is recorded 'sent' and this route's silence leaves
			// no trace in the ledger, which has one row and therefore one
			// reason per event. Without this line nobody can tell a route
			// that was asleep at 03:00 from one that never matched, and
			// that difference is the whole of whether the window is
			// configured the way its operator thinks it is.
			r.f.log.DebugContext(ctx, "alert follower: route is outside its delivery window",
				"org", r.orgID, "route", rt.ID, "alert", ev.AlertID, "event", ev.EventID,
				"severity", ev.Severity)
			held = true
			continue
		}
		// Channels unions over Route.Channels, so a rotation's answer is
		// lent to it as a one-element list rather than taught to it: the
		// route value here is this loop's own copy and never reaches the
		// store again.
		rt.Channels = chans
		open = append(open, rt)
	}
	routeIDs := make([]uuid.UUID, len(open))
	for i, rt := range open {
		routeIDs[i] = rt.ID
	}
	return routing{channels: Channels(open), held: held, routeIDs: routeIDs}, nil
}

// audienceOf is everyone a route told about an alert, for an event owed
// to them (owesTheTold): the route's own channels, unioned with the
// channels of each of its escalation steps that fired (fired, positions
// from Told) — the secondary on call or the manager a step woke precisely
// because nobody answered must hear the resolve and the acknowledgement
// too (backlog 2.146). A step is looked up by position in the route's
// ladder as it stands and resolved through channelsOf at this tick's
// instant, the construction fireStep (follow_escalate.go) uses and the
// same decision 8 the route's own channels follow; a position the ladder
// no longer has contributes nothing. Deduplicated and sorted (Channels), so
// a step repeating the route's own channel is told once.
func (r *resolution) audienceOf(ctx context.Context, rt Route, fired []int) []uuid.UUID {
	all := []Route{{Channels: r.channelsOf(ctx, rt)}}
	for _, st := range rt.Steps {
		if slices.Contains(fired, st.Position) {
			all = append(all, Route{Channels: r.channelsOf(ctx, Route{ID: rt.ID, RotationID: st.RotationID, Channels: st.ChannelIDs})})
		}
	}
	return Channels(all)
}

// channelsOf is where a route's channel source is decided: the fixed list
// it was configured with, or — when it names a rotation — whichever single
// channel that rotation puts on call.
//
// The instant asked about is r.now, THE TICK'S, never the event's At. An
// alert raised at 03:00 and caught up at 07:00 goes to whoever is on call
// at 07:00 (decision 8): the person who slept through it and has since
// handed over can do nothing about it, and their replacement can.
//
// A rotation that cannot name anybody — deleted out from under the route,
// an emptied cycle, a timezone zoneinfo no longer carries — contributes no
// channel and is logged. The event then falls through to StateUnrouted
// exactly as a channel-less route already does, which is what lights
// v0.4b's "reaches nobody" indicator. It is deliberately not an error that
// aborts the tick: one broken rotation would otherwise stop every other
// organization's alert in the same pass. That posture is also why this
// returns no error at all: every way it can fail ends in the same place,
// a route that names nobody and a line in the log saying so.
func (r *resolution) channelsOf(ctx context.Context, rt Route) []uuid.UUID {
	if rt.RotationID == nil {
		return rt.Channels
	}
	id := *rt.RotationID
	ch, ok := r.oncall[id]
	if !ok {
		rot, exc, err := r.f.rotations.Resolve(ctx, r.tx, r.orgID, id)
		if err != nil {
			r.f.log.WarnContext(ctx, "alert follower: rotation could not be read, route reaches nobody",
				"org", r.orgID, "route", rt.ID, "rotation", id, "err", err)
			ch = uuid.Nil
		} else if ch, err = oncall.ChannelAt(rot, exc, r.now); err != nil {
			r.f.log.WarnContext(ctx, "alert follower: rotation names nobody, route reaches nobody",
				"org", r.orgID, "route", rt.ID, "rotation", id, "err", err)
			ch = uuid.Nil
		}
		r.oncall[id] = ch
	}
	if ch == uuid.Nil {
		return nil
	}
	return []uuid.UUID{ch}
}

// windowOpen answers the fourth gate for one route: may this route deliver
// at this instant?
//
// No window means always. A severity the route lists as a breakthrough
// crosses a shut window and is therefore always open. severities is the
// event's live severity, plus the alert's peak for a resolve or an
// acknowledgement the route is owed (route, above); any one of them in the
// breakthrough set crosses — and crosses ONLY this gate: a maintenance
// window silences a crit too, which is what a maintenance window is for,
// so suppression is checked before this is ever asked (follow.go's
// decide).
//
// A window whose cron or timezone can no longer be parsed counts as OPEN,
// and says so at warn level. Both failure directions are wrong and only one
// of them is dangerous (decision 9): a broken window that delivers is loud,
// so somebody notices and fixes it, while a broken window that holds is
// silent and is discovered at the next outage nobody heard about. That is
// also why this returns no error — there is no failure here a caller could
// do anything useful with, and handing one upwards would only invite a
// future caller to treat it as "do not deliver".
// A window's own verdict is cached per route for the tick (r.gates),
// exactly as a rotation's answer is: it depends on the route and on r.now
// and on nothing else, so asking it once per event per matching route
// would re-parse the cron and reload the zoneinfo up to DefaultFollowBatch
// times a minute — and, far worse, would emit the warn line below once per
// EVENT rather than once per route. Five hundred identical lines a minute
// is not loud, it is a flood that buries itself and everything around it,
// which would defeat the only thing decision 9 relies on.
//
// The breakthrough check sits outside the cache because it is the one part
// that varies with the event: the cached verdict is the window's, and a
// breakthrough severity overrides it.
func (r *resolution) windowOpen(ctx context.Context, rt Route, severities ...rules.State) bool {
	if rt.Window == nil {
		return true
	}
	for _, sev := range severities {
		if slices.Contains(rt.Breakthrough, sev) {
			return true
		}
	}
	open, ok := r.gates[rt.ID]
	if !ok {
		active, err := maintenance.ActiveAt(rt.Window.ToMaintenance(rt.ID), r.now)
		if err != nil {
			r.f.log.WarnContext(ctx, "alert follower: delivery window cannot be evaluated, delivering anyway",
				"org", r.orgID, "route", rt.ID, "cron", rt.Window.Cron, "timezone", rt.Window.Timezone, "err", err)
			active = true
		}
		open = active
		r.gates[rt.ID] = open
	}
	return open
}

// muted answers whether the event's alert is muted at this tick's instant,
// through alerts.Mute — a snooze on the alert itself, an operator silence
// or a maintenance window, in that package's own order.
func (r *resolution) muted(ctx context.Context, ev PendingEvent) (bool, error) {
	a, err := r.alert(ctx, ev.AlertID)
	if err != nil {
		return false, err
	}
	target := a.Subject.MuteTarget()
	windows, ok := r.windows[target]
	if !ok {
		var err error
		windows, err = r.f.mutes.WindowsFor(ctx, r.orgID, target, r.now)
		if err != nil {
			return false, fmt.Errorf("windows for %+v: %w", target, err)
		}
		r.windows[target] = windows
	}
	return alerts.Mute(a.Alert, windows, r.now).Muted, nil
}

// alert reads one alert as this tick sees it, once per tick: the mute
// gate needs its snooze fields, and the message its agent's last contact
// (alerts.NotSeenSince, backlog 3.57).
func (r *resolution) alert(ctx context.Context, id uuid.UUID) (alerts.AlertWithHost, error) {
	if a, ok := r.alerts[id]; ok {
		return a, nil
	}
	a, err := r.f.mutes.GetAlert(ctx, r.orgID, id)
	if err != nil {
		return alerts.AlertWithHost{}, fmt.Errorf("get alert %s: %w", id, err)
	}
	r.alerts[id] = a
	return a, nil
}
