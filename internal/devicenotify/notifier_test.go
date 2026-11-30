package devicenotify

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/personalnotify"
	"github.com/noixdev/pulsix/internal/requestnotify"
)

func TestDecide(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	recent, old := now.Add(-time.Minute), now.Add(-BatchInterval)
	for name, tc := range map[string]struct {
		st                   State
		waiting, unannounced int
		want                 action
	}{
		"nothing waits":              {State{}, 0, 0, doNothing},
		"first device":               {State{}, 1, 1, doAnnounce},
		"more within the batch":      {State{Open: true, AnnouncedAt: &recent}, 3, 1, doNothing},
		"more after the batch":       {State{Open: true, AnnouncedAt: &old}, 3, 1, doAnnounce},
		"all counted, still waiting": {State{Open: true, AnnouncedAt: &old}, 3, 0, doNothing},
		"list empty again":           {State{Open: true, AnnouncedAt: &recent}, 0, 0, doClear},
		"empty, nothing open":        {State{AnnouncedAt: &recent}, 0, 0, doNothing},
		"new period after a clear":   {State{Seq: 2, AnnouncedAt: &recent}, 1, 1, doAnnounce},
	} {
		if got := decide(tc.st, tc.waiting, tc.unannounced, now); got != tc.want {
			t.Errorf("%s: decide = %v, want %v", name, got, tc.want)
		}
	}
}

type fakeSettings struct{ put *Input }

func (f *fakeSettings) GetSettings(context.Context, uuid.UUID) (Settings, error) {
	return Settings{}, nil
}
func (f *fakeSettings) PutSettings(_ context.Context, _ uuid.UUID, in Input) error {
	f.put = &in
	return nil
}

func TestSetSettingsValidates(t *testing.T) {
	store := &fakeSettings{}
	svc := NewService(store)
	ch := uuid.Must(uuid.NewV7())
	if _, err := svc.Set(context.Background(), uuid.Nil, Input{Channels: []uuid.UUID{ch, ch}}); err != nil {
		t.Fatal(err)
	}
	if len(store.put.Channels) != 1 {
		t.Fatalf("stored %v, want one channel", store.put.Channels)
	}
	if _, err := svc.Set(context.Background(), uuid.Nil, Input{Channels: []uuid.UUID{uuid.Nil}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty channel id = %v", err)
	}
	many := make([]uuid.UUID, 21)
	for i := range many {
		many[i] = uuid.Must(uuid.NewV7())
	}
	if _, err := svc.Set(context.Background(), uuid.Nil, Input{Channels: many}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("too many channels = %v", err)
	}
}

// fakeNoticeStore is the notifier's storage in memory: one organization's
// state and counts, and the step named by fail returning errStep.
type fakeNoticeStore struct {
	mu          sync.Mutex
	candidates  func() ([]uuid.UUID, error)
	state       State
	held        bool // another manager holds the state row
	waiting     int
	unannounced int
	settings    Settings
	fail        string
	saved       []State
	announced   int
	passes      []uuid.UUID
}

var errStep = errors.New("step failed")

func (f *fakeNoticeStore) step(name string) error {
	if f.fail == name {
		return errStep
	}
	return nil
}

func (f *fakeNoticeStore) Candidates(context.Context, int) ([]uuid.UUID, error) {
	return f.candidates()
}

func (f *fakeNoticeStore) InOrgTx(_ context.Context, org uuid.UUID, fn func(tx pgx.Tx) error) error {
	f.mu.Lock()
	f.passes = append(f.passes, org)
	f.mu.Unlock()
	return fn(nil)
}

func (f *fakeNoticeStore) LockState(context.Context, pgx.Tx, uuid.UUID) (State, bool, error) {
	return f.state, !f.held, f.step("lock")
}

func (f *fakeNoticeStore) Counts(context.Context, pgx.Tx, uuid.UUID) (int, int, error) {
	return f.waiting, f.unannounced, f.step("counts")
}

func (f *fakeNoticeStore) MarkAnnounced(context.Context, pgx.Tx, uuid.UUID) error {
	if err := f.step("mark"); err != nil {
		return err
	}
	f.announced++
	return nil
}

func (f *fakeNoticeStore) SaveState(_ context.Context, _ pgx.Tx, _ uuid.UUID, st State) error {
	f.saved = append(f.saved, st)
	return nil
}

func (f *fakeNoticeStore) SettingsIn(context.Context, pgx.Tx, uuid.UUID) (Settings, error) {
	return f.settings, f.step("settings")
}

func (f *fakeNoticeStore) OrgNames(context.Context, pgx.Tx, uuid.UUID) (string, string, error) {
	return "acme", "Acme", f.step("names")
}

// fakeOutbox records what was queued; Withdraw and ChannelsOf answer
// from withdrawn and listed.
type fakeOutbox struct {
	store     *fakeNoticeStore
	withdrawn map[uuid.UUID]bool
	listed    []uuid.UUID
	queued    []string
}

func (o *fakeOutbox) EnqueueAt(_ context.Context, _ pgx.Tx, _ uuid.UUID, key string, _ notify.Event, _ []uuid.UUID, _ time.Time) error {
	if err := o.store.step("enqueue"); err != nil {
		return err
	}
	o.queued = append(o.queued, key)
	return nil
}

func (o *fakeOutbox) Withdraw(context.Context, pgx.Tx, uuid.UUID, string) (map[uuid.UUID]bool, error) {
	return o.withdrawn, o.store.step("withdraw")
}

func (o *fakeOutbox) ChannelsOf(context.Context, pgx.Tx, uuid.UUID, string) ([]uuid.UUID, error) {
	return o.listed, o.store.step("channels")
}

type failingPersonal struct{ calls int }

func (p *failingPersonal) EnqueueTx(context.Context, pgx.Tx, uuid.UUID, personalnotify.Notice) error {
	p.calls++
	return errStep
}

// recordLog is a slog handler keeping each record's message.
type recordLog struct {
	mu   sync.Mutex
	msgs []string
}

func (l *recordLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *recordLog) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *recordLog) WithGroup(string) slog.Handler            { return l }
func (l *recordLog) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, r.Message)
	return nil
}

func (l *recordLog) has(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.msgs, msg)
}

var testNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func newFakeNotifier(store *fakeNoticeStore, log *recordLog) (*Notifier, *fakeOutbox) {
	out := &fakeOutbox{store: store}
	return NewNotifier(store, out, nil, "https://pulsix.example.test/", func() time.Time { return testNow }, slog.New(log)), out
}

// reachable is a setting with one enabled channel and no rotation.
func reachable() Settings {
	return Settings{Channels: []requestnotify.ChannelRef{{ID: uuid.Must(uuid.NewV7()), Name: "ops", Enabled: true}}}
}

// TestPassFailsWithoutAPartialWrite: whichever store or outbox step fails,
// the pass returns that error (so the transaction rolls back) and does not
// go on to save the state.
func TestPassFailsWithoutAPartialWrite(t *testing.T) {
	announcedAt := testNow.Add(-time.Minute)
	toAnnounce := func(f *fakeNoticeStore) { f.waiting, f.unannounced, f.settings = 1, 1, reachable() }
	toClear := func(f *fakeNoticeStore) {
		f.state = State{Seq: 1, FirstSeq: 1, Open: true, AnnouncedAt: &announcedAt}
	}
	for _, tc := range []struct {
		step  string
		setup func(*fakeNoticeStore)
	}{
		{"lock", toAnnounce},
		{"counts", toAnnounce},
		{"mark", toAnnounce},
		{"settings", toAnnounce},
		{"names", toAnnounce},
		{"enqueue", toAnnounce},
		{"withdraw", toClear},
		{"channels", toClear},
		{"names", toClear},
		{"enqueue", toClear},
	} {
		store := &fakeNoticeStore{fail: tc.step}
		tc.setup(store)
		n, out := newFakeNotifier(store, &recordLog{})
		if tc.step == "names" || tc.step == "enqueue" {
			out.listed = []uuid.UUID{uuid.Must(uuid.NewV7())} // the all-clear has someone to tell
		}
		if err := n.pass(context.Background(), uuid.Must(uuid.NewV7())); !errors.Is(err, errStep) {
			t.Errorf("%s failing (state %+v): pass = %v, want the step's error", tc.step, store.state, err)
		}
		if len(store.saved) != 0 {
			t.Errorf("%s failing: state saved %+v", tc.step, store.saved)
		}
	}
}

// TestPassLeavesAStateAnotherManagerHolds: a state row another manager has
// locked is left to it; nothing is counted or sent.
func TestPassLeavesAStateAnotherManagerHolds(t *testing.T) {
	store := &fakeNoticeStore{held: true, waiting: 1, unannounced: 1, settings: reachable()}
	n, out := newFakeNotifier(store, &recordLog{})
	if err := n.pass(context.Background(), uuid.Must(uuid.NewV7())); err != nil {
		t.Fatal(err)
	}
	if store.announced != 0 || len(out.queued) != 0 || len(store.saved) != 0 {
		t.Fatalf("acted on a held state: announced %d, queued %v, saved %v", store.announced, out.queued, store.saved)
	}
}

// TestAnnounceSurvivesAFailingPersonalQueue (backlog 4.44a): the personal
// notice failing is logged, and the channels are still told.
func TestAnnounceSurvivesAFailingPersonalQueue(t *testing.T) {
	store := &fakeNoticeStore{waiting: 2, unannounced: 2, settings: reachable()}
	log := &recordLog{}
	n, out := newFakeNotifier(store, log)
	personal := &failingPersonal{}
	n.SetPersonal(personal)
	if err := n.pass(context.Background(), uuid.Must(uuid.NewV7())); err != nil {
		t.Fatal(err)
	}
	if personal.calls != 1 || !log.has("device notification: queue personal notice") {
		t.Fatalf("personal queue calls %d, logs %v", personal.calls, log.msgs)
	}
	if len(out.queued) != 1 || len(store.saved) != 1 || !store.saved[0].Open || store.saved[0].Seq != 1 {
		t.Fatalf("queued %v, saved %+v; want the announcement despite the failure", out.queued, store.saved)
	}
}

// TestAnnounceWithoutAReachableChannelOnlyCounts: a setting whose only
// channel is disabled reaches nobody; the devices are counted, no message
// is queued and no period opens.
func TestAnnounceWithoutAReachableChannelOnlyCounts(t *testing.T) {
	off := Settings{Channels: []requestnotify.ChannelRef{{ID: uuid.Must(uuid.NewV7()), Enabled: false}}}
	store := &fakeNoticeStore{waiting: 1, unannounced: 1, settings: off}
	n, out := newFakeNotifier(store, &recordLog{})
	if err := n.pass(context.Background(), uuid.Must(uuid.NewV7())); err != nil {
		t.Fatal(err)
	}
	if store.announced != 1 || len(out.queued) != 0 || len(store.saved) != 0 {
		t.Fatalf("announced %d, queued %v, saved %+v; want counted only", store.announced, out.queued, store.saved)
	}
}

// TestTickGoesOnPastAFailingOrganization: one organization's failing pass
// is logged and the next one still runs; a failing candidate list is the
// scan's error.
func TestTickGoesOnPastAFailingOrganization(t *testing.T) {
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	store := &fakeNoticeStore{fail: "lock", candidates: func() ([]uuid.UUID, error) { return []uuid.UUID{a, b}, nil }}
	log := &recordLog{}
	n, _ := newFakeNotifier(store, log)
	if err := n.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(store.passes, []uuid.UUID{a, b}) || !log.has("device notification") {
		t.Fatalf("passes %v, logs %v; want both organizations tried and the failure logged", store.passes, log.msgs)
	}

	store.candidates = func() ([]uuid.UUID, error) { return nil, errStep }
	if err := n.Tick(context.Background()); !errors.Is(err, errStep) {
		t.Fatalf("Tick with a failing candidate list = %v", err)
	}
}

// TestRunSurvivesAPanicAndAFailedScan: Run scans at once and every
// interval; a scan that panics or fails is logged and the next one runs.
// Run returns once its context ends.
func TestRunSurvivesAPanicAndAFailedScan(t *testing.T) {
	scans := make(chan int, 8)
	var calls int
	store := &fakeNoticeStore{candidates: func() ([]uuid.UUID, error) {
		calls++
		scans <- calls
		switch calls {
		case 1:
			panic("boom")
		case 2:
			return nil, errStep
		}
		return nil, nil
	}}
	log := &recordLog{}
	n := NewNotifier(store, &fakeOutbox{store: store}, nil, "", nil, slog.New(log))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); n.Run(ctx, time.Millisecond) }()
	for want := 1; want <= 3; want++ {
		select {
		case got := <-scans:
			if got != want {
				t.Fatalf("scan %d, want %d", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("scan %d never came", want)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if !log.has("device notification scan panicked") || !log.has("device notification scan failed") {
		t.Fatalf("logs %v, want the panic and the failure", log.msgs)
	}
}

// TestRunDefaultsItsInterval: a zero interval takes DefaultInterval; the
// first scan still runs at once.
func TestRunDefaultsItsInterval(t *testing.T) {
	scanned := make(chan struct{}, 1)
	store := &fakeNoticeStore{candidates: func() ([]uuid.UUID, error) {
		scanned <- struct{}{}
		return nil, nil
	}}
	n := NewNotifier(store, &fakeOutbox{store: store}, nil, "", nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); n.Run(ctx, 0) }()
	select {
	case <-scanned:
	case <-time.After(10 * time.Second):
		t.Fatal("no scan at start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
