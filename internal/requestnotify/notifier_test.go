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
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// fakeNotices is the notifier's store without a database: claims come from
// the test, the transaction is a nil pgx.Tx the other fakes ignore.
type fakeNotices struct {
	announce, closing []Ref
	closeClaimed      bool
	closeAnnounced    bool
	status            string
	expires           time.Time
	settings          Settings
	names             Names
}

func (f *fakeNotices) ClaimToAnnounce(context.Context, int) ([]Ref, error) {
	out := f.announce
	f.announce = nil
	return out, nil
}

func (f *fakeNotices) ClaimToClose(context.Context, time.Duration, int) ([]Ref, error) {
	out := f.closing
	f.closing = nil
	return out, nil
}

func (f *fakeNotices) ClaimClose(context.Context, uuid.UUID, uuid.UUID) (bool, bool, error) {
	return f.closeClaimed, f.closeAnnounced, nil
}

func (f *fakeNotices) Names(context.Context, uuid.UUID, *uuid.UUID, *uuid.UUID, *uuid.UUID) (Names, error) {
	return f.names, nil
}

func (f *fakeNotices) InOrgTx(_ context.Context, _ uuid.UUID, fn func(tx pgx.Tx) error) error {
	return fn(nil)
}

func (f *fakeNotices) LockStatus(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) (string, time.Time, error) {
	return f.status, f.expires, nil
}

func (f *fakeNotices) SettingsIn(context.Context, pgx.Tx, uuid.UUID) (Settings, error) {
	return f.settings, nil
}

type fakeRequests struct {
	r       runrequests.Request
	targets int
	picErr  error
}

func (f *fakeRequests) Lookup(context.Context, uuid.UUID, uuid.UUID) (runrequests.Request, error) {
	return f.r, nil
}

func (f *fakeRequests) Get(context.Context, uuid.UUID, uuid.UUID) (runrequests.Request, runrequests.Picture, string, error) {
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
		status: "pending", expires: w.now.Add(time.Hour),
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
		name    string
		status  string
		expires time.Duration
	}{{"decided", "approved", time.Hour}, {"expired", "pending", 0}} {
		w := newWorld()
		w.store.status, w.store.expires = c.status, w.now.Add(c.expires)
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
	w.store.closeClaimed, w.store.closeAnnounced = true, true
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
		w.store.closeClaimed, w.store.closeAnnounced = c[0], c[1]
		w.n.Decided(context.Background(), w.org, w.reqs.r.ID)
		if len(w.outbox.queued) != 0 {
			t.Errorf("claimed %v announced %v: queued %+v", c[0], c[1], w.outbox.queued)
		}
	}
}

func TestCloseByTheScan(t *testing.T) {
	// An expired request: the scan follows it up, naming nobody as the
	// decider; a held announcement alone is withdrawn and nothing is sent.
	w := newWorld()
	w.outbox.told = []uuid.UUID{w.chA}
	w.reqs.r.Status = runrequests.StatusExpired
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID}}
	w.store.settings.Window = &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 1 || w.outbox.queued[0].ev.Request.Status != "expired" || w.outbox.queued[0].ev.Request.DecidedBy != "" {
		t.Fatalf("queued %+v", w.outbox.queued)
	}
	if want := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC); !w.outbox.queued[0].at.Equal(want) {
		t.Fatalf("the follow-up is held until %v, want the window's opening %v", w.outbox.queued[0].at, want)
	}
	w = newWorld()
	w.outbox.withdrawn = map[uuid.UUID]bool{w.chA: false}
	w.reqs.r.Status = runrequests.StatusExpired
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID}}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 0 {
		t.Fatalf("a request whose announcement never went out was followed up: %+v", w.outbox.queued)
	}
	// A request still pending (an approval put back) is not followed up.
	w = newWorld()
	w.outbox.told = []uuid.UUID{w.chA}
	w.store.closing = []Ref{{OrgID: w.org, ID: w.reqs.r.ID}}
	if err := w.n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.outbox.queued) != 0 {
		t.Fatalf("a pending request was followed up: %+v", w.outbox.queued)
	}
}
