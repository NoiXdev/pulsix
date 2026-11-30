package personalnotify

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/rules"
)

// announceKey is an alert announced at a severity (fix round 1, F6).
type announceKey struct {
	alert    uuid.UUID
	severity rules.State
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
	announced map[announceKey]time.Time
	notices   []Notice
	resolved  []uuid.UUID
	// stillHeld are the held rows this pass checked and left held; their
	// checked_at moves, so the next re-check starts with others (F4).
	stillHeld []uuid.UUID
	// backlog: the forward batch was full, so events may be left.
	backlog bool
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
	fwd, err := p.q.UndecidedPersonalAlertEvents(ctx, gen.UndecidedPersonalAlertEventsParams{OrgID: p.org, Since: p.now.Add(-Lookback), Lim: int32(p.n.batch)}) //nolint:gosec // a small constant
	if err != nil {
		return fmt.Errorf("read alert events: %w", err)
	}
	p.backlog = len(fwd) >= p.n.batch
	var held []gen.HeldPersonalAlertEventsRow
	if p.n.heldDue(p.org, p.now) {
		if held, err = p.q.HeldPersonalAlertEvents(ctx, gen.HeldPersonalAlertEventsParams{OrgID: p.org, Lim: int32(p.n.batch)}); err != nil { //nolint:gosec // a small constant
			return fmt.Errorf("read held announcements: %w", err)
		}
	}
	var evs []alertEvent
	var ids []uuid.UUID
	for _, r := range fwd {
		evs = append(evs, alertEvent{id: r.EventID, alert: r.AlertID, kind: alerts.EventKind(r.Kind)})
		ids = append(ids, r.AlertID)
	}
	for _, r := range held {
		evs = append(evs, alertEvent{id: r.EventID, alert: r.AlertID, kind: alerts.EventKind(r.Kind), held: true})
		ids = append(ids, r.AlertID)
	}
	if len(evs) == 0 {
		return nil
	}
	rows, err := p.q.ListPersonalAlertAnnounced(ctx, gen.ListPersonalAlertAnnouncedParams{OrgID: p.org, AlertIds: ids})
	if err != nil {
		return fmt.Errorf("read announced alerts: %w", err)
	}
	for _, r := range rows {
		p.announced[announceKey{r.AlertID, rules.State(r.Severity)}] = r.AnnouncedAt
	}
	for _, ev := range evs {
		if err := p.alertEvent(ctx, ev); err != nil {
			return err
		}
	}
	if len(p.stillHeld) > 0 {
		if err := p.q.TouchPersonalAlertHeld(ctx, gen.TouchPersonalAlertHeldParams{OrgID: p.org, Ids: p.stillHeld, Now: db.NullTime(&p.now)}); err != nil {
			return fmt.Errorf("mark held announcements checked: %w", err)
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
	if ev.kind == alerts.EventUnsnoozed {
		// The end of a snooze announces anew, whatever was said before.
		if err := p.forgetAnnounced(ctx, a.ID); err != nil {
			return err
		}
	}
	muted := false
	if announces(ev.kind) && a.ClosedAt == nil && !alerts.AckCovers(a.Alert) {
		if muted, err = p.muted(ctx, a); err != nil {
			return err
		}
	}
	switch decide(ev.kind, a.Alert, muted) {
	case verdictHold:
		if ev.held {
			p.stillHeld = append(p.stillHeld, ev.id)
			return nil
		}
		return p.record(ctx, ev, "held")
	case verdictAnnounce:
		if err := p.announce(ctx, a); err != nil {
			return err
		}
	case verdictResolve:
		if !slices.Contains(p.resolved, a.ID) {
			p.resolved = append(p.resolved, a.ID)
		}
	}
	return p.record(ctx, ev, "done")
}

// announce queues a's notice once per alert and severity, across passes:
// a held opening released after a rise was announced says nothing more
// (fix round 1, F6). An announcement made before a mute that has since
// ended does not count: the end of a mute announces as if the alert had
// just opened — someone unsnoozed it (which clears the record), its
// snooze ran out (fix round 2, N2), or a silence or maintenance window
// covering it ended after the announcement (fix round 3).
func (p *pass) announce(ctx context.Context, a *alerts.AlertWithHost) error {
	k := announceKey{a.ID, a.Severity}
	if at, ok := p.announced[k]; ok {
		ended, err := p.muteEndedSince(ctx, a, at)
		if err != nil {
			return err
		}
		if !ended {
			return nil
		}
	}
	p.announced[k] = p.now
	p.notices = append(p.notices, alertNotice(*a, rowOf(a.Severity)))
	if err := p.q.InsertPersonalAlertAnnounced(ctx, gen.InsertPersonalAlertAnnouncedParams{
		OrgID: p.org, AlertID: a.ID, Severity: string(a.Severity), At: p.now,
	}); err != nil {
		return fmt.Errorf("record the announcement of alert %s: %w", a.ID, err)
	}
	return nil
}

// muteEndedSince reports whether a mute of a ended after an announcement
// made at at: its snooze ran out, or a window covering it ended in
// (at, now]. The window read happens only here, for an alert announced
// before and being announced again, over at most Retention.
func (p *pass) muteEndedSince(ctx context.Context, a *alerts.AlertWithHost, at time.Time) (bool, error) {
	if beforeSnoozeEnded(at, a.Alert, p.now) {
		return true, nil
	}
	from := at
	if oldest := p.now.Add(-Retention); from.Before(oldest) {
		from = oldest
	}
	if !from.Before(p.now) {
		return false, nil
	}
	_, ended, err := p.n.alerts.LatestCoverageEnd(ctx, p.org, a.Subject.MuteTarget(), from, p.now)
	if err != nil {
		return false, fmt.Errorf("window ends of alert %s: %w", a.ID, err)
	}
	return ended, nil
}

// beforeSnoozeEnded reports whether an announcement made at at came
// before a's snooze ran out by now.
func beforeSnoozeEnded(at time.Time, a alerts.Alert, now time.Time) bool {
	return a.SnoozedUntil != nil && !a.SnoozedUntil.After(now) && at.Before(*a.SnoozedUntil)
}

func (p *pass) forgetAnnounced(ctx context.Context, alert uuid.UUID) error {
	for k := range p.announced {
		if k.alert == alert {
			delete(p.announced, k)
		}
	}
	if err := p.q.DeletePersonalAlertAnnounced(ctx, gen.DeletePersonalAlertAnnouncedParams{OrgID: p.org, AlertIds: []uuid.UUID{alert}}); err != nil {
		return fmt.Errorf("forget the announcements of alert %s: %w", alert, err)
	}
	return nil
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

// queued takes the organization's queued notices. Device notices are
// taken only when the last device notice is DeviceInterval old (or there
// was none), and all of them become one notice counting their devices:
// at once, then at most every 15 minutes while devices keep arriving,
// whatever the channel setting (fix round 1, F3).
func (p *pass) queued(ctx context.Context) error {
	last, err := p.q.GetPersonalDevicesAnnounced(ctx, p.org)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read the last device notice: %w", err)
	}
	devicesDue := !last.Valid || !p.now.Before(last.Time.Add(DeviceInterval))
	rows, err := p.q.DequeuePersonalNotices(ctx, gen.DequeuePersonalNoticesParams{OrgID: p.org, Devices: devicesDue, Lim: int32(p.n.batch)}) //nolint:gosec // a small constant
	if err != nil {
		return fmt.Errorf("take queued notices: %w", err)
	}
	devices := Notice{Event: notifyprefs.EventDeviceWaiting, Link: "agents#waiting"}
	for _, r := range rows {
		nt := Notice{Event: notifyprefs.Event(r.Event), Link: r.Link, ExcludeUser: db.UUIDOrNil(r.ExcludeUserID)}
		if err := decodeSubject(r.Subject, &nt.Subject); err != nil {
			return err
		}
		if nt.Event == notifyprefs.EventDeviceWaiting {
			devices.Subject.Devices += max(nt.Subject.Devices, 1)
			continue
		}
		p.notices = append(p.notices, nt)
	}
	if devices.Subject.Devices == 0 {
		return nil
	}
	p.notices = append(p.notices, devices)
	if err := p.q.SetPersonalDevicesAnnounced(ctx, gen.SetPersonalDevicesAnnouncedParams{OrgID: p.org, At: db.NullTime(&p.now)}); err != nil {
		return fmt.Errorf("record the device notice: %w", err)
	}
	return nil
}
