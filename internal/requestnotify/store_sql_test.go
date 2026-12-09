package requestnotify_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/requestnotify"
	"github.com/noixdev/pulsix/internal/runrequests"
)

var bg = context.Background()

// sqlWorld is an organization with a user, a template, two channels and a
// rotation, the setting service, a notifier over the real stores and
// outbox, and the run request store.
type sqlWorld struct {
	d                   *db.DB
	org, user, template uuid.UUID
	ctx                 context.Context
	chA, chB            uuid.UUID
	rotation            uuid.UUID
	settings            *requestnotify.Service
	notifier            *requestnotify.Notifier
	requests            *runrequests.SQLStore
	svc                 *runrequests.Service
}

// twoTargets is a run picture of two hosts.
type twoTargets struct{}

func (twoTargets) Picture(context.Context, uuid.UUID, runrequests.Request) (runrequests.Picture, error) {
	return runrequests.Picture{Targets: make([]runrequests.PictureHost, 2)}, nil
}

func (twoTargets) BindFollowUp(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, []uuid.UUID) (runrequests.PictureFollowUp, error) {
	return runrequests.PictureFollowUp{}, nil
}

// newSQLWorld builds the world; clock, when given, is the managers' clock
// (the run request service's and the notifier's), else time.Now.
func newSQLWorld(t *testing.T, slug string, clock ...func() time.Time) *sqlWorld {
	t.Helper()
	return newSQLWorldOn(t, testdb.Open(t), slug, clock...)
}

// newSQLWorldOn is newSQLWorld on an open database, for several
// organizations on one (the failure sweep).
func newSQLWorldOn(t *testing.T, d *db.DB, slug string, clock ...func() time.Time) *sqlWorld {
	t.Helper()
	now := time.Now
	if len(clock) > 0 {
		now = clock[0]
	}
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: "Org " + slug})
	if err != nil {
		t.Fatal(err)
	}
	w := &sqlWorld{d: d, org: org.ID, user: uuid.Must(uuid.NewV7()), template: uuid.Must(uuid.NewV7()), ctx: db.WithOrgScope(bg, org.ID)}
	if _, err := q.CreateUser(bg, gen.CreateUserParams{ID: w.user, Email: slug + "@example.test", DisplayName: "Alice " + slug}); err != nil {
		t.Fatal(err)
	}
	playbook := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(bg, `INSERT INTO playbooks (id, org_id, inline, source) VALUES ($1, $2, '- hosts: all', 'editor')`, playbook, w.org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(bg, `INSERT INTO job_templates (id, org_id, name, playbook_id, scope) VALUES ($1, $2, 'patch-all', $3, '{}')`, w.template, w.org, playbook); err != nil {
		t.Fatal(err)
	}
	channels := notify.NewSQLStore(d)
	cfg, _ := json.Marshal(notify.EmailConfig{Recipients: []string{"ops@example.test"}})
	for i, id := range []*uuid.UUID{&w.chA, &w.chB} {
		c, err := channels.CreateChannel(w.ctx, notify.Channel{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Kind: notify.KindEmail, Name: []string{"alpha", "bravo"}[i], Enabled: true, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		*id = c.ID
	}
	rotations := oncall.NewSQLStore(d)
	rot, err := rotations.Create(w.ctx, w.org, uuid.Must(uuid.NewV7()), oncall.Input{Name: "primary", PeriodDays: 7, Anchor: time.Now().Add(-time.Hour), Timezone: "UTC", Channels: []uuid.UUID{w.chB}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w.rotation = rot.ID
	store := requestnotify.NewSQLStore(d)
	w.settings = requestnotify.NewService(store)
	w.requests = runrequests.NewSQLStore(d)
	w.svc = runrequests.NewService(w.requests, twoTargets{}, nil, nil, nil, nil, now, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
	outbox := notify.NewOutbox(d, "https://pulsix.example.test", time.Now, rand.Reader, nil)
	w.notifier = requestnotify.NewNotifier(store, w.svc, outbox, rotations, "https://pulsix.example.test", now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return w
}

// request stores a pending run request asked for by w.user.
func (w *sqlWorld) request(t *testing.T, expiresIn time.Duration) uuid.UUID {
	t.Helper()
	now := time.Now()
	r := runrequests.Request{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Kind: runrequests.KindRun, TemplateID: w.template, TemplateRevision: 1,
		Reason: "please", RequestedByUser: w.user, Status: runrequests.StatusPending, CreatedAt: now, ExpiresAt: now.Add(expiresIn),
	}
	if err := w.requests.Insert(w.ctx, r); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

type delivery struct {
	channel uuid.UUID
	key     string
	kind    string
	ev      notify.Event
	due     time.Time
}

func (w *sqlWorld) deliveries(t *testing.T) []delivery {
	t.Helper()
	rows, err := w.d.Pool().Query(bg, `SELECT channel_id, event_key, event_kind, payload, next_attempt_at FROM notification_deliveries WHERE org_id = $1 ORDER BY event_key, channel_id`, w.org)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []delivery
	for rows.Next() {
		var d delivery
		var payload []byte
		if err := rows.Scan(&d.channel, &d.key, &d.kind, &payload, &d.due); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(payload, &d.ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func (w *sqlWorld) tick(t *testing.T) {
	t.Helper()
	if err := w.notifier.Tick(bg); err != nil {
		t.Fatal(err)
	}
}

func TestSQLSettingsRoundTrip(t *testing.T) {
	w := newSQLWorld(t, "rrn-settings")
	if s, err := w.settings.Get(w.ctx, w.org); err != nil || len(s.Channels) != 0 || s.Rotation != nil || s.Window != nil {
		t.Fatalf("default = %+v %v", s, err)
	}
	win := &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"}
	s, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chB, w.chA}, RotationID: &w.rotation, Window: win})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Channels) != 2 || s.Channels[0].Name != "alpha" || !s.Channels[0].Enabled || s.Channels[0].Kind != "email" ||
		s.Rotation == nil || s.Rotation.Name != "primary" || s.Window == nil || *s.Window != *win {
		t.Fatalf("stored = %+v", s)
	}
	for _, in := range []requestnotify.Input{
		{Channels: []uuid.UUID{uuid.Must(uuid.NewV7())}},
		{RotationID: ptr(uuid.Must(uuid.NewV7()))},
	} {
		if _, err := w.settings.Set(w.ctx, w.org, in); !errors.Is(err, requestnotify.ErrInvalidInput) {
			t.Errorf("%+v: %v, want ErrInvalidInput", in, err)
		}
	}
	// A refused setting changed nothing; deleting the rotation and a
	// channel clears them from the setting.
	if err := oncall.NewSQLStore(w.d).Delete(w.ctx, w.org, w.rotation); err != nil {
		t.Fatal(err)
	}
	if err := notify.NewSQLStore(w.d).DeleteChannel(w.ctx, w.org, w.chA); err != nil {
		t.Fatal(err)
	}
	s, err = w.settings.Get(w.ctx, w.org)
	if err != nil || len(s.Channels) != 1 || s.Channels[0].ID != w.chB || s.Rotation != nil || s.Window == nil {
		t.Fatalf("after deletes = %+v %v", s, err)
	}
	// Clearing it entirely.
	if s, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{}); err != nil || len(s.Channels) != 0 || s.Window != nil {
		t.Fatalf("cleared = %+v %v", s, err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestSQLAnnounceAndFollowUp(t *testing.T) {
	w := newSQLWorld(t, "rrn-flow")
	if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}, RotationID: &w.rotation}); err != nil {
		t.Fatal(err)
	}
	id := w.request(t, time.Hour)
	w.tick(t)
	w.tick(t) // a second scan announces nothing again
	got := w.deliveries(t)
	if len(got) != 2 {
		t.Fatalf("deliveries %+v, want the announcement on A and on the rotation's B", got)
	}
	for _, d := range got {
		r := d.ev.Request
		if d.key != "run-request:"+id.String()+":waiting" || d.kind != "run_request.waiting" || r == nil || r.Status != "pending" ||
			r.RequestedBy != "Alice rrn-flow" || r.Hosts == nil || *r.Hosts != 2 || d.ev.Template == nil || d.ev.Template.Name != "patch-all" ||
			d.ev.URL != "https://pulsix.example.test/o/rrn-flow/runs/requests/"+id.String() {
			t.Fatalf("announcement %+v %+v", d, r)
		}
		if time.Until(d.due) > time.Minute {
			t.Fatalf("an announcement without a window is due at %v", d.due)
		}
	}
	// The dispatcher sent both; the rejection is followed up on both
	// channels at once.
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Reject(w.ctx, w.org, id, w.user); err != nil {
		t.Fatal(err)
	}
	w.notifier.Decided(w.ctx, w.org, id)
	w.notifier.Decided(w.ctx, w.org, id) // taken once
	w.tick(t)
	closed := 0
	for _, d := range w.deliveries(t) {
		if d.key == "run-request:"+id.String()+":closed" {
			closed++
			if d.kind != "run_request.closed" || d.ev.Request.Status != "rejected" || d.ev.Request.DecidedBy != "Alice rrn-flow" {
				t.Fatalf("follow-up %+v %+v", d, d.ev.Request)
			}
		}
	}
	if closed != 2 {
		t.Fatalf("%d follow-ups, want one per told channel", closed)
	}
}

func TestSQLHeldAnnouncementIsWithdrawnOnDecision(t *testing.T) {
	w := newSQLWorld(t, "rrn-held")
	// A window that opened an hour ago for one minute: shut now, open again
	// tomorrow.
	at := time.Now().UTC().Add(-time.Hour)
	win := &alertroutes.Window{Cron: cronAt(at), Duration: time.Minute, Timezone: "UTC"}
	if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}, Window: win}); err != nil {
		t.Fatal(err)
	}
	id := w.request(t, time.Hour)
	w.tick(t)
	got := w.deliveries(t)
	if len(got) != 1 || time.Until(got[0].due) < 20*time.Hour {
		t.Fatalf("deliveries %+v, want one held until tomorrow", got)
	}
	if _, err := w.svc.Reject(w.ctx, w.org, id, w.user); err != nil {
		t.Fatal(err)
	}
	w.notifier.Decided(w.ctx, w.org, id)
	if got := w.deliveries(t); len(got) != 0 {
		t.Fatalf("deliveries %+v, want the held announcement withdrawn and no follow-up", got)
	}
}

// cronAt is the daily cron of t's minute and hour.
func cronAt(t time.Time) string {
	return fmtInt(t.Minute()) + " " + fmtInt(t.Hour()) + " * * *"
}

func fmtInt(n int) string {
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestSQLScanCatchUp(t *testing.T) {
	w := newSQLWorld(t, "rrn-scan")
	rejected := w.request(t, time.Hour)
	approvedNow := w.request(t, time.Hour)
	approvedOld := w.request(t, time.Hour)
	expired := w.request(t, time.Hour)
	waiting := w.request(t, time.Hour)
	neverAnnounced := w.request(t, time.Hour)
	// A review approved now: only a run's or a retry's approval can go
	// back to pending, so any other kind is followed up without the settle
	// (review finding 4: reviews closed by resuming their item).
	reviewApproved := w.request(t, time.Hour)
	if _, err := w.d.Pool().Exec(bg, `UPDATE run_requests SET kind = 'schedule_review', payload = '{}' WHERE id = $1`, reviewApproved); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{rejected, approvedNow, approvedOld, expired, waiting, reviewApproved} {
		if _, err := w.d.Pool().Exec(bg, `UPDATE run_requests SET notified_waiting_at = now() WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id     uuid.UUID
		status runrequests.Status
		at     time.Time
	}{{rejected, runrequests.StatusRejected, time.Now()}, {approvedNow, runrequests.StatusApproved, time.Now()}, {approvedOld, runrequests.StatusApproved, time.Now().Add(-10 * time.Minute)}, {neverAnnounced, runrequests.StatusRejected, time.Now()}, {reviewApproved, runrequests.StatusApproved, time.Now()}} {
		if ok, err := w.requests.Decide(w.ctx, w.org, c.id, c.status, w.user, c.at, "", jobs.ApprovedRun{}, nil); err != nil || !ok {
			t.Fatalf("decide %v: %v %v", c.id, ok, err)
		}
	}
	if _, err := w.d.Pool().Exec(bg, `UPDATE run_requests SET expires_at = $2 WHERE id = $1`, expired, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	w.tick(t)
	closed := map[uuid.UUID]bool{}
	rows, err := w.d.Pool().Query(bg, `SELECT id, notified_closed_at IS NOT NULL FROM run_requests WHERE org_id = $1`, w.org)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id uuid.UUID
		var c bool
		if err := rows.Scan(&id, &c); err != nil {
			t.Fatal(err)
		}
		closed[id] = c
	}
	rows.Close()
	want := map[uuid.UUID]bool{rejected: true, approvedNow: false, approvedOld: true, expired: true, waiting: false, neverAnnounced: false, reviewApproved: true}
	for id, c := range want {
		if closed[id] != c {
			t.Errorf("%v: closed %v, want %v", id, closed[id], c)
		}
	}
}

// TestSQLExpiryFollowUpWithALaggingManagerClock pins review finding 1: a
// manager whose clock runs a minute behind the database follows up a
// request expired on its clock as expired — the claim's selection and the
// status it reports are judged at one instant, the manager's (backlog
// 2.165; TestNoticeClaimsFollowTheManagerClock skews both ways).
func TestSQLExpiryFollowUpWithALaggingManagerClock(t *testing.T) {
	lagging := func() time.Time { return time.Now().Add(-time.Minute) }
	w := newSQLWorld(t, "rrn-lag", lagging)
	if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	id := w.request(t, time.Hour)
	w.tick(t)
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
		t.Fatal(err)
	}
	// Expired ten seconds ago by the manager's clock.
	if _, err := w.d.Pool().Exec(bg, `UPDATE run_requests SET expires_at = $2 WHERE id = $1`, id, lagging().Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	w.tick(t)
	var closed []delivery
	for _, d := range w.deliveries(t) {
		if d.kind == "run_request.closed" {
			closed = append(closed, d)
		}
	}
	if len(closed) != 1 || closed[0].ev.Request.Status != "expired" {
		t.Fatalf("follow-ups %+v, want one saying expired", closed)
	}
}

// TestSQLSettingsRefuseAnotherOrganizationsChannelAndRotation pins review
// finding 8: a real channel or rotation of another organization is
// refused like an unknown one (the composite foreign keys).
func TestSQLSettingsRefuseAnotherOrganizationsChannelAndRotation(t *testing.T) {
	w := newSQLWorld(t, "rrn-mine")
	other := newSQLWorld(t, "rrn-theirs")
	for name, in := range map[string]requestnotify.Input{
		"channel":  {Channels: []uuid.UUID{other.chA}},
		"rotation": {RotationID: &other.rotation},
	} {
		if _, err := w.settings.Set(w.ctx, w.org, in); !errors.Is(err, requestnotify.ErrInvalidInput) {
			t.Errorf("another organization's %s: %v, want ErrInvalidInput", name, err)
		}
	}
	if s, err := w.settings.Get(w.ctx, w.org); err != nil || len(s.Channels) != 0 || s.Rotation != nil {
		t.Fatalf("setting after the refusals = %+v %v", s, err)
	}
}

// countingOutbox counts the messages a notifier queues, under a lock.
type countingOutbox struct {
	*notify.Outbox
	mu     *sync.Mutex
	queued map[string]int
}

func (c countingOutbox) EnqueueAt(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, key string, ev notify.Event, channels []uuid.UUID, at time.Time) error {
	c.mu.Lock()
	c.queued[key]++
	c.mu.Unlock()
	return c.Outbox.EnqueueAt(ctx, tx, orgID, key, ev, channels, at)
}

// TestSQLTwoManagersTakeEachRequestOnce pins review finding 8: two
// notifiers scanning the same database at once queue each announcement
// and each follow-up once between them (the claims, not the delivery
// key's ON CONFLICT, which would hide a second queueing).
func TestSQLTwoManagersTakeEachRequestOnce(t *testing.T) {
	w := newSQLWorld(t, "rrn-two")
	if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	queued := map[string]int{}
	notifiers := make([]*requestnotify.Notifier, 2)
	for i := range notifiers {
		ob := countingOutbox{Outbox: notify.NewOutbox(w.d, "https://pulsix.example.test", time.Now, rand.Reader, nil), mu: &mu, queued: queued}
		notifiers[i] = requestnotify.NewNotifier(requestnotify.NewSQLStore(w.d), w.svc, ob, oncall.NewSQLStore(w.d), "https://pulsix.example.test", time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	ids := make([]uuid.UUID, 8)
	for i := range ids {
		ids[i] = w.request(t, time.Hour)
	}
	tickBoth := func() {
		var wg sync.WaitGroup
		for _, n := range notifiers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := n.Tick(bg); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	tickBoth()
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := w.svc.Reject(w.ctx, w.org, id, w.user); err != nil {
			t.Fatal(err)
		}
	}
	tickBoth()
	for _, id := range ids {
		for _, key := range []string{"run-request:" + id.String() + ":waiting", "run-request:" + id.String() + ":closed"} {
			if queued[key] != 1 {
				t.Errorf("%s queued %d times, want once", key, queued[key])
			}
		}
	}
}

// TestSQLDecidedDoesNotStarveThePool pins fix round 2's N1: a follow-up
// must never ask the pool for a second connection while its own
// transaction holds one. With a pool of two and four decisions followed
// up at once, a close that read the request inside its transaction left
// every connection held by a transaction waiting for another, until the
// 10 s DecidedTimeout lost the follow-ups (the hazard
// inventory/concurrency_test.go pins for UpdateGroup).
func TestSQLDecidedDoesNotStarveThePool(t *testing.T) {
	w := newSQLWorld(t, "rrn-pool")
	if _, err := w.settings.Set(w.ctx, w.org, requestnotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	ids := make([]uuid.UUID, 4)
	for i := range ids {
		ids[i] = w.request(t, time.Hour)
	}
	w.tick(t)
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := w.svc.Reject(w.ctx, w.org, id, w.user); err != nil {
			t.Fatal(err)
		}
	}

	small, err := db.OpenAsRole(bg, testdb.URL(t)+"&pool_max_conns=2", "pulsix_app")
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	svc := runrequests.NewService(runrequests.NewSQLStore(small), twoTargets{}, nil, nil, nil, nil, time.Now, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
	n := requestnotify.NewNotifier(requestnotify.NewSQLStore(small), svc, notify.NewOutbox(small, "https://pulsix.example.test", time.Now, rand.Reader, nil),
		oncall.NewSQLStore(small), "https://pulsix.example.test", time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))

	began := time.Now()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			n.Decided(w.ctx, w.org, id)
		}()
	}
	close(start)
	wg.Wait()
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("four follow-ups on a pool of two took %v", took)
	}
	closed := 0
	for _, d := range w.deliveries(t) {
		if d.kind == "run_request.closed" {
			closed++
		}
	}
	if closed != len(ids) {
		t.Fatalf("%d follow-ups queued, want %d", closed, len(ids))
	}
}
