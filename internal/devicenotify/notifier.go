package devicenotify

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/personalnotify"
	"github.com/noixdev/pulsix/internal/requestnotify"
)

// Tuning (plan R17).
const (
	// DefaultInterval is how often each manager scans.
	DefaultInterval = 10 * time.Second
	// BatchInterval is how long, while an announcement is outstanding, the
	// next one waits: newly waiting devices are counted into it.
	BatchInterval = 15 * time.Minute
	// batch bounds the organizations one scan looks at.
	batch = 50
)

// Outbox queues messages (notify.Outbox).
type Outbox interface {
	EnqueueAt(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string, ev notify.Event, channels []uuid.UUID, at time.Time) error
	Withdraw(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string) (map[uuid.UUID]bool, error)
	ChannelsOf(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string) ([]uuid.UUID, error)
}

// State is an organization's notification state.
type State struct {
	// Seq numbers the announcements; FirstSeq is the first of the open
	// period.
	Seq, FirstSeq int
	// Open: announcements went out and no all-clear yet.
	Open        bool
	AnnouncedAt *time.Time
}

// NoticeStore is the notifier's storage (SQLStore). Every method taking a
// tx runs on it, so a pass is one transaction on one connection.
type NoticeStore interface {
	// Candidates lists the organizations with waiting devices not yet
	// counted or an open period, across every organization.
	Candidates(ctx context.Context, limit int) ([]uuid.UUID, error)
	InOrgTx(ctx context.Context, orgID uuid.UUID, fn func(tx pgx.Tx) error) error
	// LockState locks the organization's state, creating it; ok is false
	// when another manager holds it.
	LockState(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (st State, ok bool, err error)
	Counts(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (waiting, unannounced int, err error)
	MarkAnnounced(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) error
	SaveState(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, st State) error
	SettingsIn(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (Settings, error)
	OrgNames(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (slug, name string, err error)
}

// PersonalQueue takes the personal notice of newly waiting devices inside
// the pass's transaction (personalnotify.Queue, backlog 4.44a); a failure
// leaves the transaction usable.
type PersonalQueue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, n personalnotify.Notice) error
}

// Notifier announces waiting devices and follows the announcements up.
type Notifier struct {
	store     NoticeStore
	outbox    Outbox
	rotations requestnotify.Rotations
	personal  PersonalQueue
	publicURL string
	now       func() time.Time
	log       *slog.Logger
}

// SetPersonal hands every announcement to the personal notifications too,
// whatever the organization's channel setting says. They inherit this
// notifier's batching: at once, then at most every BatchInterval.
func (n *Notifier) SetPersonal(p PersonalQueue) { n.personal = p }

// NewNotifier wires the notifier; nil now and log take defaults.
func NewNotifier(store NoticeStore, outbox Outbox, rotations requestnotify.Rotations, publicURL string, now func() time.Time, log *slog.Logger) *Notifier {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Notifier{store: store, outbox: outbox, rotations: rotations, publicURL: strings.TrimRight(publicURL, "/"), now: now, log: log}
}

func waitingKey(org uuid.UUID, seq int) string {
	return "devices-waiting:" + org.String() + ":" + strconv.Itoa(seq)
}

func clearedKey(org uuid.UUID, seq int) string {
	return "devices-cleared:" + org.String() + ":" + strconv.Itoa(seq)
}

// action is what a pass does for one organization.
type action int

const (
	doNothing action = iota
	doAnnounce
	doClear
)

// decide picks the pass's action: announce newly waiting devices at once
// when no period is open, else once the last announcement is
// BatchInterval old; send the all-clear once an open period's list is
// empty.
func decide(st State, waiting, unannounced int, now time.Time) action {
	switch {
	case unannounced > 0 && (!st.Open || st.AnnouncedAt == nil || !now.Before(st.AnnouncedAt.Add(BatchInterval))):
		return doAnnounce
	case st.Open && waiting == 0:
		return doClear
	}
	return doNothing
}

// Tick runs one pass over the candidate organizations; a failing one is
// logged and the rest go on.
func (n *Notifier) Tick(ctx context.Context) error {
	orgs, err := n.store.Candidates(ctx, batch)
	if err != nil {
		return fmt.Errorf("list device notification candidates: %w", err)
	}
	for _, org := range orgs {
		if err := n.pass(ctx, org); err != nil {
			n.log.ErrorContext(ctx, "device notification", "org", org, "err", err)
		}
	}
	return nil
}

// pass handles one organization in one transaction holding its state row.
func (n *Notifier) pass(ctx context.Context, org uuid.UUID) error {
	return n.store.InOrgTx(ctx, org, func(tx pgx.Tx) error {
		st, ok, err := n.store.LockState(ctx, tx, org)
		if err != nil || !ok {
			return err
		}
		waiting, unannounced, err := n.store.Counts(ctx, tx, org)
		if err != nil {
			return err
		}
		now := n.now()
		switch decide(st, waiting, unannounced, now) {
		case doAnnounce:
			return n.announce(ctx, tx, org, st, waiting, unannounced, now)
		case doClear:
			return n.clear(ctx, tx, org, st, now)
		}
		return nil
	})
}

// announce counts the newly waiting devices into a message to the
// setting's channels, held until the delivery window opens. Without a
// channel or a rotation the devices are only marked counted.
func (n *Notifier) announce(ctx context.Context, tx pgx.Tx, org uuid.UUID, st State, waiting, unannounced int, now time.Time) error {
	if err := n.store.MarkAnnounced(ctx, tx, org); err != nil {
		return err
	}
	if n.personal != nil {
		nt := personalnotify.Notice{Event: notifyprefs.EventDeviceWaiting, Subject: personalnotify.Subject{Devices: unannounced}, Link: "agents#waiting"}
		if err := n.personal.EnqueueTx(ctx, tx, org, nt); err != nil {
			n.log.ErrorContext(ctx, "device notification: queue personal notice", "org", org, "err", err)
		}
	}
	s, err := n.store.SettingsIn(ctx, tx, org)
	if err != nil {
		return err
	}
	if !s.ReachesAnyone() {
		return nil
	}
	at := requestnotify.ReleaseAt(ctx, n.log, s.Window, now)
	channels := requestnotify.DeliveryChannels(ctx, n.log, n.rotations, tx, org, s, at)
	if len(channels) == 0 {
		return nil
	}
	ev, err := n.event(ctx, tx, org, notify.EventDevicesWaiting, &notify.DevicesSummary{Waiting: waiting, New: unannounced}, now)
	if err != nil {
		return err
	}
	st.Seq++
	if !st.Open {
		st.FirstSeq, st.Open = st.Seq, true
	}
	st.AnnouncedAt = &now
	if err := n.outbox.EnqueueAt(ctx, tx, org, waitingKey(org, st.Seq), ev, channels, at); err != nil {
		return err
	}
	return n.store.SaveState(ctx, tx, org, st)
}

// clear closes an open period: announcements still held are withdrawn,
// and every channel that was (or may have been) told hears the all-clear
// at once, whatever the window says (2.117 R15).
func (n *Notifier) clear(ctx context.Context, tx pgx.Tx, org uuid.UUID, st State, now time.Time) error {
	var told []uuid.UUID
	for seq := st.FirstSeq; seq <= st.Seq; seq++ {
		withdrawn, err := n.outbox.Withdraw(ctx, tx, org, waitingKey(org, seq))
		if err != nil {
			return err
		}
		chans, err := n.outbox.ChannelsOf(ctx, tx, org, waitingKey(org, seq))
		if err != nil {
			return err
		}
		for _, ch := range chans {
			if !slices.Contains(told, ch) {
				told = append(told, ch)
			}
		}
		for ch, attempted := range withdrawn {
			if attempted && !slices.Contains(told, ch) {
				told = append(told, ch)
			}
		}
	}
	st.Open = false
	if len(told) > 0 {
		slices.SortFunc(told, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		ev, err := n.event(ctx, tx, org, notify.EventDevicesCleared, &notify.DevicesSummary{}, now)
		if err != nil {
			return err
		}
		if err := n.outbox.EnqueueAt(ctx, tx, org, clearedKey(org, st.Seq), ev, told, now); err != nil {
			return err
		}
	}
	return n.store.SaveState(ctx, tx, org, st)
}

// event builds a message: counts and the link to the Agents page's
// waiting list, nothing else.
func (n *Notifier) event(ctx context.Context, tx pgx.Tx, org uuid.UUID, kind notify.EventKind, d *notify.DevicesSummary, now time.Time) (notify.Event, error) {
	slug, name, err := n.store.OrgNames(ctx, tx, org)
	if err != nil {
		return notify.Event{}, fmt.Errorf("read the organization: %w", err)
	}
	return notify.Event{
		Kind: kind, At: now, Org: notify.OrgRef{ID: org, Slug: slug, Name: name}, Devices: d,
		URL: n.publicURL + "/o/" + slug + "/agents#waiting",
	}, nil
}

// Run scans every interval (DefaultInterval when zero) until ctx ends. A
// panic in a scan is logged and the next scan runs.
func (n *Notifier) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		n.tickSafely(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (n *Notifier) tickSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			n.log.ErrorContext(ctx, "device notification scan panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if err := n.Tick(ctx); err != nil && ctx.Err() == nil {
		n.log.ErrorContext(ctx, "device notification scan failed", "err", err)
	}
}
