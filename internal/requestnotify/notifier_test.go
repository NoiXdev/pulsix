package requestnotify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/personalnotify"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// fakeNotices is the notifier's store without a database: claims come from
// the test, the transaction is a nil pgx.Tx the other fakes ignore.
type fakeNotices struct {
	announce, closing []Ref
	closeClaimed      bool
	closeAnnounced    bool
	closeStatus       string
	status            string
	open              bool
	settings          Settings
	names             Names
	// settingsReads counts the setting reads outside a transaction.
	settingsReads int
}

func (f *fakeNotices) ClaimToAnnounce(context.Context, time.Time, int) ([]Ref, error) {
	out := f.announce
	f.announce = nil
	return out, nil
}

func (f *fakeNotices) ClaimToClose(context.Context, time.Time, time.Duration, int) ([]Ref, error) {
	out := f.closing
	f.closing = nil
	return out, nil
}

func (f *fakeNotices) ClaimClose(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, bool, runrequests.Status, error) {
	return f.closeClaimed, f.closeAnnounced, runrequests.Status(f.closeStatus), nil
}

func (f *fakeNotices) Settings(context.Context, uuid.UUID) (Settings, error) {
	f.settingsReads++
	return f.settings, nil
}

func (f *fakeNotices) Names(context.Context, uuid.UUID, *uuid.UUID, *uuid.UUID, *uuid.UUID) (Names, error) {
	return f.names, nil
}

// InOrgTx fails on a cancelled context, as a database transaction would.
func (f *fakeNotices) InOrgTx(ctx context.Context, _ uuid.UUID, fn func(tx pgx.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(nil)
}

func (f *fakeNotices) LockStatus(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, time.Time) (string, bool, error) {
	return f.status, f.open, nil
}

func (f *fakeNotices) SettingsIn(context.Context, pgx.Tx, uuid.UUID) (Settings, error) {
	return f.settings, nil
}

type fakeRequests struct {
	r       runrequests.Request
	targets int
	picErr  error
	// lookups and gets count the reads.
	lookups, gets int
}

func (f *fakeRequests) Lookup(context.Context, uuid.UUID, uuid.UUID) (runrequests.Request, error) {
	f.lookups++
	return f.r, nil
}

func (f *fakeRequests) Get(context.Context, uuid.UUID, uuid.UUID) (runrequests.Request, runrequests.Picture, string, error) {
	f.gets++
	return f.r, runrequests.Picture{Targets: make([]runrequests.PictureHost, f.targets)}, "fp", f.picErr
}

type queuedMsg struct {
	key      string
	ev       notify.Event
	channels []uuid.UUID
	at       time.Time
}

type fakeOutbox struct {
	queued    []queuedMsg
	withdrawn map[uuid.UUID]bool
	told      []uuid.UUID
}

func (f *fakeOutbox) EnqueueAt(_ context.Context, _ pgx.Tx, _ uuid.UUID, key string, ev notify.Event, channels []uuid.UUID, at time.Time) error {
	f.queued = append(f.queued, queuedMsg{key, ev, channels, at})
	return nil
}

func (f *fakeOutbox) Withdraw(context.Context, pgx.Tx, uuid.UUID, string) (map[uuid.UUID]bool, error) {
	return f.withdrawn, nil
}

func (f *fakeOutbox) ChannelsOf(context.Context, pgx.Tx, uuid.UUID, string) ([]uuid.UUID, error) {
	return f.told, nil
}

type fakeRotations struct {
	rot oncall.Rotation
	exc []oncall.Exception
	err error
}

func (f *fakeRotations) Resolve(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) (oncall.Rotation, []oncall.Exception, error) {
	return f.rot, f.exc, f.err
}

// world is a notifier over fakes, a run request an assistant token made
// and a setting with an enabled and a disabled channel.
type world struct {
	n          *Notifier
	store      *fakeNotices
	reqs       *fakeRequests
	outbox     *fakeOutbox
	rotations  *fakeRotations
	now        time.Time
	org        uuid.UUID
	chA, chOff uuid.UUID
}

func newWorld() *world {
	w := &world{
		now: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC), org: uuid.New(), chA: uuid.New(), chOff: uuid.New(),
		outbox: &fakeOutbox{}, rotations: &fakeRotations{},
	}
	tok, user := uuid.New(), uuid.New()
	w.reqs = &fakeRequests{targets: 3, r: runrequests.Request{
		ID: uuid.New(), OrgID: w.org, Kind: runrequests.KindRun, TemplateID: uuid.New(), Reason: "SECRET-REASON patch now",
		RequestedByUser: user, RequestedByToken: &tok, TokenName: "claude-laptop", Status: runrequests.StatusPending,
		ExpiresAt: w.now.Add(time.Hour),
		Overrides: &runrequests.Overrides{ExtraVars: map[string]any{"release": "EXTRA-VALUE"}},
	}}
	w.store = &fakeNotices{
		status: "pending", open: true,
		settings: Settings{Channels: []ChannelRef{{ID: w.chA, Enabled: true}, {ID: w.chOff, Enabled: false}}},
		names:    Names{OrgSlug: "acme", OrgName: "Acme", Template: "patch-all", RequestedBy: "Alice", DecidedBy: "Bob"},
	}
	w.n = NewNotifier(w.store, w.reqs, w.outbox, w.rotations, "https://pulsix.example/", func() time.Time { return w.now }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return w
}

func (w *world) announce(t *testing.T) {
	t.Helper()
	w.store.announce = []Ref{{OrgID: w.org, ID: w.reqs.r.ID}}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestNotifierAnnouncesAPendingRequest(t *testing.T) {
	w := newWorld()
	w.announce(t)
	if len(w.outbox.queued) != 1 {
		t.Fatalf("queued %+v, want one announcement", w.outbox.queued)
	}
	q := w.outbox.queued[0]
	if q.key != "run-request:"+w.reqs.r.ID.String()+":waiting" || !slices.Equal(q.channels, []uuid.UUID{w.chA}) || !q.at.Equal(w.now) {
		t.Fatalf("queued %+v, want the enabled channel at once", q)
	}
	r := q.ev.Request
	if q.ev.Kind != notify.EventRunRequestWaiting || r == nil || r.Kind != "run" || r.Status != "pending" || r.RequestedBy != "claude-laptop" ||
		!r.ViaToken || r.Hosts == nil || *r.Hosts != 3 || !r.ExpiresAt.Equal(w.reqs.r.ExpiresAt) || r.DecidedBy != "" {
		t.Fatalf("summary %+v", r)
	}
	if q.ev.Template == nil || q.ev.Template.Name != "patch-all" || q.ev.Org.Slug != "acme" ||
		q.ev.URL != "https://pulsix.example/o/acme/runs/requests/"+w.reqs.r.ID.String() {
		t.Fatalf("event %+v", q.ev)
	}
	payload, _ := json.Marshal(q.ev)
	for _, leak := range []string{"SECRET-REASON", "EXTRA-VALUE", "release"} {
		if strings.Contains(string(payload), leak) {
			t.Errorf("the message carries %q: %s", leak, payload)
		}
	}
}

func TestNotifierSkipsARequestDecidedMeanwhile(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		open   bool
	}{{"decided", "approved", true}, {"expired", "pending", false}} {
		w := newWorld()
		w.store.status, w.store.open = c.status, c.open
		w.announce(t)
		if len(w.outbox.queued) != 0 {
			t.Errorf("%s: queued %+v", c.name, w.outbox.queued)
		}
	}
	// No channel and no rotation: nothing is queued.
	w := newWorld()
	w.store.settings = Settings{}
	w.announce(t)
	if len(w.outbox.queued) != 0 {
		t.Errorf("without channels: queued %+v", w.outbox.queued)
	}
}

func TestNotifierAnnouncementWithoutHosts(t *testing.T) {
	w := newWorld()
	w.reqs.picErr = errors.New("inventory does not render")
	w.reqs.r.RequestedByToken, w.reqs.r.TokenName = nil, ""
	w.announce(t)
	r := w.outbox.queued[0].ev.Request
	if r.Hosts != nil || r.ViaToken || r.RequestedBy != "Alice" {
		t.Fatalf("summary %+v, want no host count and the person", r)
	}
	w = newWorld()
	w.reqs.r.Kind, w.reqs.r.TemplateID = runrequests.KindTrigger, uuid.Nil
	w.announce(t)
	if ev := w.outbox.queued[0].ev; ev.Request.Hosts != nil || ev.Template != nil {
		t.Fatalf("a trigger request without a template: %+v", ev)
	}
}

func TestNotifierHoldsUntilTheWindowOpens(t *testing.T) {
	w := newWorld()
	// Weekdays 07:00 to 18:00 in Berlin; now is Saturday 11:00 Berlin.
	w.store.settings.Window = &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"}
	w.announce(t)
	want := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC) // Monday 07:00 CET
	if got := w.outbox.queued[0].at; !got.Equal(want) {
		t.Fatalf("held until %v, want %v", got, want)
	}
	// Inside the window it goes at once; a broken window counts as open.
	for _, win := range []*alertroutes.Window{
		{Cron: "0 7 * * *", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"},
		{Cron: "not a cron", Duration: time.Hour, Timezone: "UTC"},
	} {
		w := newWorld()
		w.store.settings.Window = win
		w.announce(t)
		if got := w.outbox.queued[0].at; !got.Equal(w.now) {
			t.Errorf("%+v: at %v, want now", win, got)
		}
	}
}

func TestDeliveryChannelsAddTheRotationOnCallAtRelease(t *testing.T) {
	w := newWorld()
	first, second := uuid.New(), uuid.New()
	// A daily rotation handing over at 07:00 UTC, second on call now; the
	// window holds the message until 07:00 the next day, when first is.
	w.rotations.rot = oncall.Rotation{ID: uuid.New(), PeriodDays: 1, Anchor: time.Date(2026, 11, 27, 7, 0, 0, 0, time.UTC), Timezone: "UTC", Channels: []uuid.UUID{first, second}}
	w.store.settings.Rotation = &RotationRef{ID: w.rotations.rot.ID}
	w.store.settings.Window = &alertroutes.Window{Cron: "0 7 * * *", Duration: time.Hour, Timezone: "UTC"}
	w.announce(t)
	if got := w.outbox.queued[0].channels; !slices.Equal(got, []uuid.UUID{w.chA, first}) {
		t.Fatalf("channels %v, want A and the one on call at 07:00 on the 29th (%v)", got, first)
	}
	// The rotation's channel already in the list counts once; an
	// unreadable rotation adds nothing.
	w = newWorld()
	w.rotations.rot = oncall.Rotation{ID: uuid.New(), PeriodDays: 7, Anchor: w.now.Add(-time.Hour), Timezone: "UTC", Channels: []uuid.UUID{w.chA}}
	w.store.settings.Rotation = &RotationRef{ID: w.rotations.rot.ID}
	w.announce(t)
	if got := w.outbox.queued[0].channels; !slices.Equal(got, []uuid.UUID{w.chA}) {
		t.Fatalf("channels %v, want A once", got)
	}
	w = newWorld()
	w.rotations.err = oncall.ErrNotFound
	w.store.settings.Rotation = &RotationRef{ID: uuid.New()}
	w.announce(t)
	if got := w.outbox.queued[0].channels; !slices.Equal(got, []uuid.UUID{w.chA}) {
		t.Fatalf("channels %v, want A alone", got)
	}
}

func TestCloseSendsOneFollowUpPerToldChannel(t *testing.T) {
	w := newWorld()
	held, retrying, sent := uuid.New(), uuid.New(), uuid.New()
	w.outbox.withdrawn = map[uuid.UUID]bool{held: false, retrying: true}
	w.outbox.told = []uuid.UUID{sent}
	w.reqs.r.Status = runrequests.StatusRejected
	decider := uuid.New()
	w.reqs.r.DecidedBy = &decider
	w.store.closeClaimed, w.store.closeAnnounced, w.store.closeStatus = true, true, "rejected"
	w.n.Decided(context.Background(), w.org, w.reqs.r.ID)
	if len(w.outbox.queued) != 1 {
		t.Fatalf("queued %+v", w.outbox.queued)
	}
	q := w.outbox.queued[0]
	if q.key != "run-request:"+w.reqs.r.ID.String()+":closed" || len(q.channels) != 2 || !slices.Contains(q.channels, sent) || !slices.Contains(q.channels, retrying) {
		t.Fatalf("follow-up %+v, want the sent and the attempted channel, not the held one", q)
	}
	if r := q.ev.Request; q.ev.Kind != notify.EventRunRequestClosed || r.Status != "rejected" || r.DecidedBy != "Bob" {
		t.Fatalf("follow-up event %+v", r)
	}
	if notify.Compose(q.ev).Title != "Run request rejected by Bob: patch-all" {
		t.Fatalf("title %q", notify.Compose(q.ev).Title)
	}

	// Taken by the scan already, or never announced: nothing.
	for _, c := range [][2]bool{{false, true}, {true, false}} {
		w := newWorld()
		w.outbox.told = []uuid.UUID{sent}
		w.reqs.r.Status = runrequests.StatusApproved
		w.store.closeClaimed, w.store.closeAnnounced, w.store.closeStatus = c[0], c[1], "approved"
		w.n.Decided(context.Background(), w.org, w.reqs.r.ID)
		if len(w.outbox.queued) != 0 {
			t.Errorf("claimed %v announced %v: queued %+v", c[0], c[1], w.outbox.queued)
		}
	}
}

func TestCloseByTheScan(t *testing.T) {
	// An expired request: the scan follows it up, naming nobody as the
	// decider, at once even though the window is shut (plan R15: whoever
	// was told hears the all-clear; a window holds only the announcement).
	w := newWorld()
	w.outbox.told = []uuid.UUID{w.chA}
	w.reqs.r.Status = runrequests.StatusExpired
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID, Status: runrequests.StatusExpired}}
	w.store.settings.Window = &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 1 || w.outbox.queued[0].ev.Request.Status != "expired" || w.outbox.queued[0].ev.Request.DecidedBy != "" {
		t.Fatalf("queued %+v", w.outbox.queued)
	}
	if got := w.outbox.queued[0].at; !got.Equal(w.now) {
		t.Fatalf("the follow-up waits until %v under a shut window, want it at once (%v)", got, w.now)
	}
	// A request whose announcement never went out: withdrawn, no follow-up,
	// and the request is not even read.
	w = newWorld()
	w.outbox.withdrawn = map[uuid.UUID]bool{w.chA: false}
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID, Status: runrequests.StatusExpired}}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 0 || w.reqs.lookups != 0 {
		t.Fatalf("a request whose announcement never went out: queued %+v, %d reads", w.outbox.queued, w.reqs.lookups)
	}
	// A claim that does not say the request ended is not followed up.
	w = newWorld()
	w.outbox.told = []uuid.UUID{w.chA}
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID, Status: runrequests.StatusPending}}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 0 {
		t.Fatalf("a pending request was followed up: %+v", w.outbox.queued)
	}
}

// TestExpiryIsTheDatabases pins review finding 1: whether a request
// expired is the database's judgement on both paths, never the manager's
// clock, which may lag behind it or run ahead.
func TestExpiryIsTheDatabases(t *testing.T) {
	// The scan's claim says expired; the manager, behind, still reads it
	// pending. It is followed up as expired.
	w := newWorld()
	w.outbox.told = []uuid.UUID{w.chA}
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID, Status: runrequests.StatusExpired}}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 1 || w.outbox.queued[0].ev.Request.Status != "expired" {
		t.Fatalf("queued %+v, want an expiry follow-up", w.outbox.queued)
	}
	// The manager, ahead, reads a request expired that the database holds
	// open: it is announced, as pending.
	w = newWorld()
	w.reqs.r.Status = runrequests.StatusExpired
	w.announce(t)
	if len(w.outbox.queued) != 1 || w.outbox.queued[0].ev.Request.Status != "pending" {
		t.Fatalf("queued %+v, want the announcement", w.outbox.queued)
	}
}

// TestNotifierReadsTheSettingFirst pins review finding 5: an organization
// that chose no channel and no rotation costs no request read and no run
// picture.
func TestNotifierReadsTheSettingFirst(t *testing.T) {
	w := newWorld()
	w.store.settings = Settings{Channels: []ChannelRef{{ID: w.chOff, Enabled: false}}}
	w.announce(t)
	if len(w.outbox.queued) != 0 || w.reqs.lookups != 0 || w.reqs.gets != 0 {
		t.Fatalf("queued %+v after %d lookups and %d pictures, want nothing read", w.outbox.queued, w.reqs.lookups, w.reqs.gets)
	}
}

// TestDecidedOutlivesTheRequestContext pins review finding 3: the
// follow-up of a decision does not depend on the HTTP request that made it.
func TestDecidedOutlivesTheRequestContext(t *testing.T) {
	w := newWorld()
	w.outbox.told = []uuid.UUID{w.chA}
	w.reqs.r.Status = runrequests.StatusApproved
	w.store.closeClaimed, w.store.closeAnnounced, w.store.closeStatus = true, true, "approved"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.n.Decided(ctx, w.org, w.reqs.r.ID)
	if len(w.outbox.queued) != 1 {
		t.Fatalf("queued %+v, want the follow-up despite the cancelled request", w.outbox.queued)
	}
}

type fakePersonal struct{ notices []personalnotify.Notice }

func (f *fakePersonal) EnqueueTx(_ context.Context, _ pgx.Tx, _ uuid.UUID, n personalnotify.Notice) error {
	f.notices = append(f.notices, n)
	return nil
}

// TestNotifierQueuesThePersonalNoticeWithoutChannels (backlog 4.44a): a
// waiting request reaches the personal notifications whatever the
// channel setting says, naming its kind and template, never its reason
// or vars, and not for its requester (fix round 1, F11); a request decided
// meanwhile, or expired by the database's clock, is not queued (F7).
func TestNotifierQueuesThePersonalNoticeWithoutChannels(t *testing.T) {
	w := newWorld()
	p := &fakePersonal{}
	w.n.SetPersonal(p)
	w.store.settings = Settings{}
	w.announce(t)
	if len(p.notices) != 1 || len(w.outbox.queued) != 0 {
		t.Fatalf("personal %+v, channels %+v", p.notices, w.outbox.queued)
	}
	n := p.notices[0]
	if n.Event != notifyprefs.EventRunRequestWaiting || n.Subject != (personalnotify.Subject{RequestKind: "run", Template: "patch-all"}) ||
		n.Link != "runs/requests/"+w.reqs.r.ID.String() || n.ExcludeUser != w.reqs.r.RequestedByUser {
		t.Fatalf("notice %+v", n)
	}
	raw, _ := json.Marshal(n.Subject)
	for _, leak := range []string{"SECRET-REASON", "EXTRA-VALUE", "claude-laptop"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the notice carries %q: %s", leak, raw)
		}
	}
	for name, set := range map[string]func(w *world){
		"decided":                 func(w *world) { w.reqs.r.Status = runrequests.StatusApproved },
		"expired by the database": func(w *world) { w.store.open = false },
		"decided by the database": func(w *world) { w.store.status = "rejected" },
	} {
		w := newWorld()
		p := &fakePersonal{}
		w.n.SetPersonal(p)
		set(w)
		w.announce(t)
		if len(p.notices) != 0 {
			t.Errorf("%s: queued %+v", name, p.notices)
		}
	}
}

// TestNotifierReadsTheRequestOnce (fix round 1, F7): with channels and
// personal notifications both wired, the request is looked up once and
// both are queued.
func TestNotifierReadsTheRequestOnce(t *testing.T) {
	w := newWorld()
	p := &fakePersonal{}
	w.n.SetPersonal(p)
	w.announce(t)
	if w.reqs.lookups != 1 || len(p.notices) != 1 || len(w.outbox.queued) != 1 {
		t.Fatalf("%d lookups, personal %+v, channels %+v", w.reqs.lookups, p.notices, w.outbox.queued)
	}
	if p.notices[0].Subject.Template != "patch-all" {
		t.Fatalf("notice %+v", p.notices[0])
	}
}
