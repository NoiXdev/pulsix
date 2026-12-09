package requestnotify

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/clock"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/personalnotify"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// Tuning of the notifier's scans (plan R7, R9).
const (
	// DefaultInterval is how often each manager scans.
	DefaultInterval = 10 * time.Second
	// ApprovalSettle is how long an approval must stand before the scan
	// follows it up: a failed enqueue puts an approved request back to
	// pending, and the direct path after a successful approval claims it
	// long before this.
	ApprovalSettle = 5 * time.Minute
	// DecidedTimeout bounds the follow-up of a decision, which runs
	// detached from the request that made the decision (plan R13).
	DecidedTimeout = 10 * time.Second
	// batch bounds one scan's claims of each kind.
	batch = 50
)

// Requests reads a request for its message (runrequests.Service).
type Requests interface {
	// Lookup is the request with its effective status and token name.
	Lookup(ctx context.Context, orgID, id uuid.UUID) (runrequests.Request, error)
	// Get is the request with its run picture, for a run's host count.
	Get(ctx context.Context, orgID, id uuid.UUID) (runrequests.Request, runrequests.Picture, string, error)
}

// Outbox queues messages for delivery (notify.Outbox).
type Outbox interface {
	EnqueueAt(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string, ev notify.Event, channels []uuid.UUID, at time.Time) error
	Withdraw(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string) (map[uuid.UUID]bool, error)
	ChannelsOf(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string) ([]uuid.UUID, error)
}

// Rotations reads an on-call rotation inside tx (oncall.Store).
type Rotations interface {
	Resolve(ctx context.Context, tx pgx.Tx, orgID, rotationID uuid.UUID) (oncall.Rotation, []oncall.Exception, error)
}

// Ref names one request a scan claimed. Status is, for a follow-up's
// claim, how the request ended as the database judged it (approved,
// rejected or expired by the database's clock, plan R12); unset for an
// announcement's.
type Ref struct {
	OrgID, ID uuid.UUID
	Status    runrequests.Status
}

// Names are the names a message carries, read when it is built.
type Names struct {
	OrgSlug, OrgName, Template, RequestedBy, DecidedBy string
}

// NoticeStore is the notifier's own storage (SQLStore).
//
// Every claim and lock judges expiry and the approval settle at now, the
// manager's time: a request's expires_at and decided_at are written from the
// manager's clock, so they are never compared with the database's now()
// (backlog 2.165).
type NoticeStore interface {
	// ClaimToAnnounce marks and returns pending requests not yet announced
	// and unexpired at now, across every organization.
	ClaimToAnnounce(ctx context.Context, now time.Time, limit int) ([]Ref, error)
	// ClaimToClose marks and returns announced requests that ended by now
	// and were not followed up: rejected, approved (a run or a retry at
	// least settle before now), or expired, with that end as Ref.Status.
	ClaimToClose(ctx context.Context, now time.Time, settle time.Duration, limit int) ([]Ref, error)
	// ClaimClose marks one request's follow-up as taken; claimed is false
	// when it was taken already, announced false when the request was
	// never announced; status is its end at now.
	ClaimClose(ctx context.Context, orgID, id uuid.UUID, now time.Time) (claimed, announced bool, status runrequests.Status, err error)
	// Settings is the organization's setting, read on its own.
	Settings(ctx context.Context, orgID uuid.UUID) (Settings, error)
	Names(ctx context.Context, orgID uuid.UUID, template, requestedBy, decidedBy *uuid.UUID) (Names, error)
	// InOrgTx runs fn in one transaction scoped to orgID.
	InOrgTx(ctx context.Context, orgID uuid.UUID, fn func(tx pgx.Tx) error) error
	// LockStatus is the request's stored status and whether it has not
	// expired at now, under a share lock tx holds to its end.
	LockStatus(ctx context.Context, tx pgx.Tx, orgID, id uuid.UUID, now time.Time) (status string, open bool, err error)
	// SettingsIn is the organization's setting, read in tx.
	SettingsIn(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (Settings, error)
}

// PersonalQueue takes the personal notice of a waiting request inside the
// announcement's transaction (personalnotify.Queue, backlog 4.44a); the
// personal notifier fans it out to the members who may approve.
type PersonalQueue interface {
	EnqueueTx(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, n personalnotify.Notice) error
}

// Notifier announces run requests that wait for approval and follows up
// their end, on the channels the organization's setting names.
type Notifier struct {
	store     NoticeStore
	requests  Requests
	outbox    Outbox
	rotations Rotations
	personal  PersonalQueue
	publicURL string
	now       func() time.Time
	log       *slog.Logger
}

// SetPersonal hands every request this notifier announces to the personal
// notifications too, whatever the organization's channel setting says.
func (n *Notifier) SetPersonal(p PersonalQueue) { n.personal = p }

// NewNotifier wires the notifier; nil now and log take defaults.
func NewNotifier(store NoticeStore, requests Requests, outbox Outbox, rotations Rotations, publicURL string, now func() time.Time, log *slog.Logger) *Notifier {
	if now == nil {
		now = time.Now
	}
	now = clock.Checked("requestnotify", now)
	if log == nil {
		log = slog.Default()
	}
	return &Notifier{store: store, requests: requests, outbox: outbox, rotations: rotations,
		publicURL: strings.TrimRight(publicURL, "/"), now: now, log: log}
}

// waitingKey and closedKey are a request's two event keys; the outbox
// queues each at most once per channel.
func waitingKey(id uuid.UUID) string { return "run-request:" + id.String() + ":waiting" }
func closedKey(id uuid.UUID) string  { return "run-request:" + id.String() + ":closed" }

// Tick runs one scan: it announces the requests that started waiting and
// follows up those that ended. A failing request is logged and skipped;
// its claim stands, so it is not retried (plan R7).
func (n *Notifier) Tick(ctx context.Context) error {
	refs, err := n.store.ClaimToAnnounce(ctx, n.now(), batch)
	if err != nil {
		return fmt.Errorf("claim run requests to announce: %w", err)
	}
	for _, r := range refs {
		if err := n.announce(ctx, r); err != nil {
			n.log.ErrorContext(ctx, "run request notification: announce", "org", r.OrgID, "request_id", r.ID, "err", err)
		}
	}
	refs, err = n.store.ClaimToClose(ctx, n.now(), ApprovalSettle, batch)
	if err != nil {
		return fmt.Errorf("claim run requests to close: %w", err)
	}
	for _, r := range refs {
		if err := n.close(ctx, r); err != nil {
			n.log.ErrorContext(ctx, "run request notification: follow up", "org", r.OrgID, "request_id", r.ID, "err", err)
		}
	}
	return nil
}

// Decided implements runrequests.DecisionNotifier: it follows up a
// decision at once, unless the scan took it already or the request was
// never announced. Failures are logged only. It runs detached from ctx's
// cancellation (a client that disconnects after its approval must not
// lose the follow-up between the claim and the queueing), bounded by
// DecidedTimeout; synchronously, because it costs one claim and one
// short transaction when nobody was told (plan R13).
func (n *Notifier) Decided(ctx context.Context, orgID, id uuid.UUID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DecidedTimeout)
	defer cancel()
	claimed, announced, status, err := n.store.ClaimClose(ctx, orgID, id, n.now())
	if err != nil {
		n.log.ErrorContext(ctx, "run request notification: claim the follow-up", "org", orgID, "request_id", id, "err", err)
		return
	}
	if !claimed || !announced {
		return
	}
	if err := n.close(ctx, Ref{OrgID: orgID, ID: id, Status: status}); err != nil {
		n.log.ErrorContext(ctx, "run request notification: follow up", "org", orgID, "request_id", id, "err", err)
	}
}

// announce queues the waiting message of r for the setting's channels, at
// the delivery window's next opening when it is shut, and, with personal
// notifications wired, the personal notice (backlog 4.44a). An
// organization without a channel or a rotation and without personal
// notifications costs nothing more than the setting's read (plan R16).
// The request is read once; whether it still waits is the database's
// judgement at the notifier's time, under the share lock both queueings
// happen in (plan R12; 4.44a fix round 1, F7; backlog 2.165). A request decided or expired meanwhile is
// announced nowhere.
func (n *Notifier) announce(ctx context.Context, ref Ref) error {
	ctx = db.WithOrgScope(ctx, ref.OrgID)
	s, err := n.store.Settings(ctx, ref.OrgID)
	if err != nil {
		return fmt.Errorf("read the setting: %w", err)
	}
	reaches := s.ReachesAnyone()
	if !reaches && n.personal == nil {
		return nil
	}
	r, err := n.requests.Lookup(ctx, ref.OrgID, ref.ID)
	if err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	// Expired by the request service's reading is not final: the locked
	// read below decides, at the notifier's time (plan R12).
	if r.Status != runrequests.StatusPending && r.Status != runrequests.StatusExpired {
		return nil
	}
	r.Status = runrequests.StatusPending
	var ev notify.Event
	var template string
	if reaches {
		if ev, err = n.event(ctx, r, notify.EventRunRequestWaiting, n.hosts(ctx, r)); err != nil {
			return err
		}
		if ev.Template != nil {
			template = ev.Template.Name
		}
	} else if r.TemplateID != uuid.Nil {
		names, err := n.store.Names(ctx, r.OrgID, &r.TemplateID, nil, nil)
		if err != nil {
			return fmt.Errorf("read the names: %w", err)
		}
		template = names.Template
	}
	return n.store.InOrgTx(ctx, ref.OrgID, func(tx pgx.Tx) error {
		status, open, err := n.store.LockStatus(ctx, tx, ref.OrgID, ref.ID, n.now())
		if err != nil {
			return fmt.Errorf("lock the request: %w", err)
		}
		if status != string(runrequests.StatusPending) || !open {
			return nil
		}
		if n.personal != nil {
			n.announcePersonally(ctx, tx, r, template)
		}
		if !reaches {
			return nil
		}
		s, err := n.store.SettingsIn(ctx, tx, ref.OrgID)
		if err != nil {
			return err
		}
		at := releaseAt(ctx, n.log, s.Window, n.now())
		channels := n.channels(ctx, tx, ref.OrgID, s, at)
		if len(channels) == 0 {
			return nil
		}
		return n.outbox.EnqueueAt(ctx, tx, ref.OrgID, waitingKey(ref.ID), ev, channels, at)
	})
}

// announcePersonally queues the personal notice of a request that waits,
// inside the announcement's transaction under a savepoint: its kind and
// template and the link to it, never its reason or vars, and not for its
// own requester (4.44a plan R10, R18; fix round 1, F11). A failure is
// logged and leaves the channel announcement alone.
func (n *Notifier) announcePersonally(ctx context.Context, tx pgx.Tx, r runrequests.Request, template string) {
	nt := personalnotify.Notice{Event: notifyprefs.EventRunRequestWaiting,
		Subject: personalnotify.Subject{RequestKind: string(r.Kind), Template: template},
		Link:    "runs/requests/" + r.ID.String(), ExcludeUser: r.RequestedByUser}
	if err := n.personal.EnqueueTx(ctx, tx, r.OrgID, nt); err != nil {
		n.log.ErrorContext(ctx, "run request notification: queue personal notice", "org", r.OrgID, "request_id", r.ID, "err", err)
	}
}

// close follows up an announced request that ended as ref.Status says:
// its announcement is withdrawn wherever it has not gone out, and the
// follow-up goes to every channel that was (or may have been) told, at
// once whatever the delivery window says: whoever was told hears the
// all-clear, and a window holds only the announcement (plan R15). The
// request is read only when someone was told.
//
// Two short transactions, and the reads between them on their own: a
// read inside a transaction would ask the pool for a second connection
// while the transaction holds one, and a few follow-ups at once exhaust a
// small pool that way (fix round 2, N1; the hazard internal/notify's
// Outbox doc and inventory's UpdateGroup record). A crash between the two
// loses the follow-up, as at-most-once already allows (plan R7).
func (n *Notifier) close(ctx context.Context, ref Ref) error {
	switch ref.Status {
	case runrequests.StatusApproved, runrequests.StatusRejected, runrequests.StatusExpired:
	default:
		return nil
	}
	ctx = db.WithOrgScope(ctx, ref.OrgID)
	var told []uuid.UUID
	err := n.store.InOrgTx(ctx, ref.OrgID, func(tx pgx.Tx) error {
		withdrawn, err := n.outbox.Withdraw(ctx, tx, ref.OrgID, waitingKey(ref.ID))
		if err != nil {
			return err
		}
		if told, err = n.outbox.ChannelsOf(ctx, tx, ref.OrgID, waitingKey(ref.ID)); err != nil {
			return err
		}
		for ch, attempted := range withdrawn {
			if attempted && !slices.Contains(told, ch) {
				told = append(told, ch)
			}
		}
		return nil
	})
	if err != nil || len(told) == 0 {
		return err
	}
	slices.SortFunc(told, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	r, err := n.requests.Lookup(ctx, ref.OrgID, ref.ID)
	if err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	// The end the claim saw, by the database's clock (plan R12).
	r.Status = ref.Status
	ev, err := n.event(ctx, r, notify.EventRunRequestClosed, nil)
	if err != nil {
		return err
	}
	return n.store.InOrgTx(ctx, ref.OrgID, func(tx pgx.Tx) error {
		return n.outbox.EnqueueAt(ctx, tx, ref.OrgID, closedKey(ref.ID), ev, told, n.now())
	})
}

// channels is where an announcement released at at goes: the setting's
// enabled channels plus the rotation's channel on call at that instant.
// A rotation that cannot be read or names nobody adds nothing (logged).
func (n *Notifier) channels(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, s Settings, at time.Time) []uuid.UUID {
	return DeliveryChannels(ctx, n.log, n.rotations, tx, orgID, s, at)
}

// DeliveryChannels is where a message released at at goes under s: the
// setting's enabled channels plus the rotation's channel on call at that
// instant. A rotation that cannot be read or names nobody adds nothing
// (logged). Device notifications (backlog 3.137b) use it too.
func DeliveryChannels(ctx context.Context, log *slog.Logger, rotations Rotations, tx pgx.Tx, orgID uuid.UUID, s Settings, at time.Time) []uuid.UUID {
	var out []uuid.UUID
	for _, c := range s.Channels {
		if c.Enabled {
			out = append(out, c.ID)
		}
	}
	if s.Rotation == nil {
		return out
	}
	rot, exc, err := rotations.Resolve(ctx, tx, orgID, s.Rotation.ID)
	if err == nil {
		var ch uuid.UUID
		if ch, err = oncall.ChannelAt(rot, exc, at); err == nil {
			if !slices.Contains(out, ch) {
				out = append(out, ch)
			}
			return out
		}
	}
	log.WarnContext(ctx, "notification: the rotation names nobody, its channel is left out",
		"org", orgID, "rotation", s.Rotation.ID, "err", err)
	return out
}

// hosts is the number of hosts a run or retry request targets, from its
// run picture; nil for the other kinds and when the picture fails.
func (n *Notifier) hosts(ctx context.Context, r runrequests.Request) *int {
	if r.Kind != runrequests.KindRun && r.Kind != runrequests.KindRetryFailed {
		return nil
	}
	_, p, _, err := n.requests.Get(ctx, r.OrgID, r.ID)
	if err != nil {
		n.log.WarnContext(ctx, "run request notification: the run picture failed, the host count is left out",
			"org", r.OrgID, "request_id", r.ID, "err", err)
		return nil
	}
	count := len(p.Targets)
	return &count
}

// event builds a request's message. It names, counts and links; it never
// carries the reason, the overrides or any value (plan R6).
func (n *Notifier) event(ctx context.Context, r runrequests.Request, kind notify.EventKind, hosts *int) (notify.Event, error) {
	var template *uuid.UUID
	if r.TemplateID != uuid.Nil {
		template = &r.TemplateID
	}
	names, err := n.store.Names(ctx, r.OrgID, template, &r.RequestedByUser, r.DecidedBy)
	if err != nil {
		return notify.Event{}, fmt.Errorf("read the names: %w", err)
	}
	sum := &notify.RequestSummary{
		ID: r.ID, Kind: string(r.Kind), Status: string(r.Status), RequestedBy: names.RequestedBy,
		Hosts: hosts, ExpiresAt: r.ExpiresAt,
	}
	if r.RequestedByToken != nil && r.TokenName != "" {
		sum.RequestedBy, sum.ViaToken = r.TokenName, true
	}
	if kind == notify.EventRunRequestClosed && r.Status != runrequests.StatusExpired {
		sum.DecidedBy = names.DecidedBy
	}
	ev := notify.Event{
		Kind: kind, At: n.now(), Org: notify.OrgRef{ID: r.OrgID, Slug: names.OrgSlug, Name: names.OrgName}, Request: sum,
		URL: n.publicURL + "/o/" + names.OrgSlug + "/runs/requests/" + r.ID.String(),
	}
	if template != nil && names.Template != "" {
		ev.Template = &notify.NamedRef{ID: r.TemplateID, Name: names.Template}
	}
	return ev, nil
}
