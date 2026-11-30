package devicenotify_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/devicenotify"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/personalnotify"
)

var bg = context.Background()

type world struct {
	d          *db.DB
	org, zone  uuid.UUID
	link       uuid.UUID
	ctx        context.Context
	chA, chB   uuid.UUID
	settings   *devicenotify.Service
	notifier   *devicenotify.Notifier
	store      *devicenotify.SQLStore
	outbox     *notify.Outbox
	mu         sync.Mutex
	now        time.Time
	hostSerial int
}

func (w *world) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *world) advance(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func newWorld(t *testing.T, slug string) *world {
	t.Helper()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: "Org " + slug})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{d: d, org: org.ID, ctx: db.WithOrgScope(bg, org.ID), now: time.Now(), zone: uuid.Must(uuid.NewV7()), link: uuid.Must(uuid.NewV7())}
	if _, err := d.Pool().Exec(bg, `INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'default', 'Default')`, w.zone, w.org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(bg, `INSERT INTO rollout_links (id, org_id, name, display_name, zone_id, max_devices, expires_at)
		VALUES ($1, $2, 'staff', 'Staff', $3, 100, now() + interval '1 day')`, w.link, w.org, w.zone); err != nil {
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
	w.store = devicenotify.NewSQLStore(d)
	w.settings = devicenotify.NewService(w.store)
	w.outbox = notify.NewOutbox(d, "https://pulsix.example.test", time.Now, rand.Reader, nil)
	w.notifier = w.newNotifier()
	return w
}

func (w *world) newNotifier() *devicenotify.Notifier {
	return devicenotify.NewNotifier(w.store, w.outbox, oncall.NewSQLStore(w.d), "https://pulsix.example.test", w.clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// device adds a waiting device of the link.
func (w *world) device(t *testing.T) uuid.UUID {
	t.Helper()
	w.hostSerial++
	id := uuid.Must(uuid.NewV7())
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO hosts (id, org_id, zone_id, name, kind) VALUES ($1, $2, $3, $4, 'client')`,
		id, w.org, w.zone, "pc-"+uuid.NewString()[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO rollout_devices (org_id, host_id, link_id) VALUES ($1, $2, $3)`, w.org, id, w.link); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) approve(t *testing.T, host uuid.UUID) {
	t.Helper()
	if _, err := w.d.Pool().Exec(bg, `UPDATE rollout_devices SET approved_at = now() WHERE host_id = $1`, host); err != nil {
		t.Fatal(err)
	}
}

func (w *world) tick(t *testing.T) {
	t.Helper()
	if err := w.notifier.Tick(bg); err != nil {
		t.Fatal(err)
	}
}

type delivery struct {
	channel uuid.UUID
	key     string
	kind    string
	ev      notify.Event
	due     time.Time
}

func (w *world) deliveries(t *testing.T) []delivery {
	t.Helper()
	rows, err := w.d.Pool().Query(bg, `SELECT channel_id, event_key, event_kind, payload, next_attempt_at FROM notification_deliveries WHERE org_id = $1 ORDER BY created_at, event_key, channel_id`, w.org)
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

func TestSQLSettingsRoundTrip(t *testing.T) {
	w := newWorld(t, "dn-settings")
	win := &alertroutes.Window{Cron: "0 7 * * 1-5", Duration: 11 * time.Hour, Timezone: "Europe/Berlin"}
	s, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}, Window: win})
	if err != nil || len(s.Channels) != 1 || s.Channels[0].Name != "alpha" || s.Window == nil || s.Window.Duration != 11*time.Hour {
		t.Fatalf("set = %+v, %v", s, err)
	}
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{uuid.Must(uuid.NewV7())}}); err == nil {
		t.Fatal("unknown channel stored")
	}
}

func TestDeviceNotifierBatches(t *testing.T) {
	w := newWorld(t, "dn-batch")
	w.device(t)
	// No setting: the devices are counted and nobody is told.
	w.tick(t)
	if got := w.deliveries(t); len(got) != 0 {
		t.Fatalf("deliveries without a setting: %+v", got)
	}
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA, w.chB}}); err != nil {
		t.Fatal(err)
	}
	w.device(t)
	w.device(t)
	w.tick(t)
	got := w.deliveries(t)
	// The device that waited before the setting is counted in too (fix
	// round 1, finding 7).
	if len(got) != 2 || got[0].kind != "devices.waiting" || got[0].ev.Devices == nil || got[0].ev.Devices.Waiting != 3 || got[0].ev.Devices.New != 3 ||
		got[0].ev.URL != "https://pulsix.example.test/o/dn-batch/agents#waiting" {
		t.Fatalf("first announcement = %+v", got)
	}
	// Another device within the batch interval waits for the next message.
	w.device(t)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 2 {
		t.Fatalf("announced within the batch interval: %+v", got)
	}
	w.advance(devicenotify.BatchInterval)
	w.tick(t)
	got = w.deliveries(t)
	if len(got) != 4 || got[2].ev.Devices.Waiting != 4 || got[2].ev.Devices.New != 1 || got[2].key == got[0].key {
		t.Fatalf("second announcement = %+v", got)
	}
	// Nothing new: nothing more.
	w.advance(devicenotify.BatchInterval)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 4 {
		t.Fatalf("repeated: %+v", got)
	}
}

func TestDeviceNotifierFollowsUpWhenEmpty(t *testing.T) {
	w := newWorld(t, "dn-clear")
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	a, b := w.device(t), w.device(t)
	w.tick(t)
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1`, w.org); err != nil {
		t.Fatal(err)
	}
	w.approve(t, a)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 1 {
		t.Fatalf("follow-up while one still waits: %+v", got)
	}
	// Rejecting deletes the host, which takes its waiting entry along.
	if _, err := w.d.Pool().Exec(bg, `DELETE FROM hosts WHERE id = $1`, b); err != nil {
		t.Fatal(err)
	}
	w.tick(t)
	got := w.deliveries(t)
	if len(got) != 2 || got[1].kind != "devices.cleared" || got[1].channel != w.chA {
		t.Fatalf("follow-up = %+v", got)
	}
	w.tick(t)
	if got := w.deliveries(t); len(got) != 2 {
		t.Fatalf("second follow-up: %+v", got)
	}
}

func TestDeviceNotifierWithdrawsAHeldAnnouncement(t *testing.T) {
	w := newWorld(t, "dn-held")
	// A window that opened an hour from now: shut at the announcement.
	opens := w.clock().Add(time.Hour).UTC()
	win := &alertroutes.Window{Cron: cronAt(opens), Duration: time.Hour, Timezone: "UTC"}
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}, Window: win}); err != nil {
		t.Fatal(err)
	}
	host := w.device(t)
	w.tick(t)
	got := w.deliveries(t)
	if len(got) != 1 || got[0].due.Before(opens.Add(-time.Minute)) {
		t.Fatalf("held announcement = %+v (opens %v)", got, opens)
	}
	w.approve(t, host)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 0 {
		t.Fatalf("after the list emptied: %+v, want the held announcement withdrawn and no follow-up", got)
	}
}

// cronAt is a daily cron firing at t's minute and hour (UTC).
func cronAt(t time.Time) string {
	return itoa(t.Minute()) + " " + itoa(t.Hour()) + " * * *"
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestSQLDeviceNotifyTwoManagers(t *testing.T) {
	w := newWorld(t, "dn-two")
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	w.device(t)
	other := w.newNotifier()
	var wg sync.WaitGroup
	for _, n := range []*devicenotify.Notifier{w.notifier, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := n.Tick(bg); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := w.deliveries(t); len(got) != 1 {
		t.Fatalf("two managers announced %d times", len(got))
	}
}

// TestDeviceNotifierAnnouncesTheBacklogOnceSetUp: devices that started
// waiting before anyone could be told are announced once a setting that
// reaches someone is saved (fix round 1, finding 7).
func TestDeviceNotifierAnnouncesTheBacklogOnceSetUp(t *testing.T) {
	w := newWorld(t, "dn-backlog")
	w.device(t)
	w.device(t)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 0 {
		t.Fatalf("deliveries without a setting: %+v", got)
	}
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	w.tick(t)
	got := w.deliveries(t)
	if len(got) != 1 || got[0].ev.Devices.Waiting != 2 || got[0].ev.Devices.New != 2 {
		t.Fatalf("backlog announcement = %+v", got)
	}
	// Saving a setting that reaches nobody resets nothing.
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{}); err != nil {
		t.Fatal(err)
	}
	var unannounced int
	if err := w.d.Pool().QueryRow(bg, `SELECT count(*) FROM rollout_devices WHERE org_id = $1 AND notified_at IS NULL`, w.org).Scan(&unannounced); err != nil || unannounced != 0 {
		t.Fatalf("unannounced after an empty setting = %d, %v", unannounced, err)
	}
}

// TestDeviceNotifierSecondSaveAnnouncesNothing: saving a setting that
// already reached someone again (here: adding a channel) does not
// re-announce the devices already counted while the period is open (fix
// round 2, finding B).
func TestDeviceNotifierSecondSaveAnnouncesNothing(t *testing.T) {
	w := newWorld(t, "dn-resave")
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	w.device(t)
	w.device(t)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 1 {
		t.Fatalf("first announcement = %+v", got)
	}
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA, w.chB}}); err != nil {
		t.Fatal(err)
	}
	w.advance(devicenotify.BatchInterval)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 1 {
		t.Fatalf("a second save re-announced: %+v", got)
	}
}

// TestDeviceNotifierQueuesThePersonalNotice (backlog 4.44a): newly waiting
// devices are handed to the personal notifications in the pass's
// transaction, counted, with the link to the waiting list, also without a
// channel setting.
func TestDeviceNotifierQueuesThePersonalNotice(t *testing.T) {
	w := newWorld(t, "dn-personal")
	w.notifier.SetPersonal(personalnotify.NewQueue(w.d))
	w.device(t)
	w.device(t)
	w.tick(t)
	w.tick(t)
	var n, devices int
	var link string
	if err := w.d.Pool().QueryRow(bg, `SELECT count(*), max((subject->>'devices')::int), max(link) FROM personal_notify_queue WHERE org_id = $1 AND event = 'device_waiting'`, w.org).Scan(&n, &devices, &link); err != nil {
		t.Fatal(err)
	}
	if n != 1 || devices != 2 || link != "agents#waiting" {
		t.Fatalf("personal notices = %d (devices %d, link %q), want one for two devices", n, devices, link)
	}
}

// TestSQLSettingsGetAndUnknownRotation: Get returns the setting as Set
// stored it, and a rotation that does not exist is an invalid setting
// (400), not a storage failure.
func TestSQLSettingsGetAndUnknownRotation(t *testing.T) {
	w := newWorld(t, "dn-get")
	if s, err := w.settings.Get(w.ctx, w.org); err != nil || s.ReachesAnyone() {
		t.Fatalf("get before any setting = %+v, %v; want the zero setting", s, err)
	}
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chB}}); err != nil {
		t.Fatal(err)
	}
	s, err := w.settings.Get(w.ctx, w.org)
	if err != nil || len(s.Channels) != 1 || s.Channels[0].ID != w.chB || s.Channels[0].Name != "bravo" || s.Rotation != nil || s.Window != nil {
		t.Fatalf("get = %+v, %v", s, err)
	}
	unknown := uuid.Must(uuid.NewV7())
	_, err = w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}, RotationID: &unknown})
	if !errors.Is(err, devicenotify.ErrInvalidInput) {
		t.Fatalf("unknown rotation = %v, want ErrInvalidInput", err)
	}
	if s, err := w.settings.Get(w.ctx, w.org); err != nil || len(s.Channels) != 1 || s.Channels[0].ID != w.chB {
		t.Fatalf("a refused setting changed the stored one: %+v, %v", s, err)
	}
}

// TestSQLLockStateSkipsAHeldRow: while one manager's pass holds an
// organization's state row, another's LockState reports it held instead of
// waiting, and its pass leaves the organization alone.
func TestSQLLockStateSkipsAHeldRow(t *testing.T) {
	w := newWorld(t, "dn-held-row")
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA}}); err != nil {
		t.Fatal(err)
	}
	w.device(t)
	// The state row exists before the two passes meet, as after any
	// earlier pass: a row one transaction is still inserting would make
	// the other's insert wait for it.
	if err := w.store.InOrgTx(bg, w.org, func(tx pgx.Tx) error {
		_, _, err := w.store.LockState(bg, tx, w.org)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err := w.store.InOrgTx(bg, w.org, func(tx pgx.Tx) error {
		if _, ok, err := w.store.LockState(bg, tx, w.org); err != nil || !ok {
			t.Fatalf("first lock = %v, %v", ok, err)
		}
		other := devicenotify.NewSQLStore(w.d)
		return other.InOrgTx(bg, w.org, func(tx2 pgx.Tx) error {
			_, ok, err := other.LockState(bg, tx2, w.org)
			if err != nil || ok {
				t.Fatalf("second lock while held = %v, %v; want not ok", ok, err)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.deliveries(t); len(got) != 0 {
		t.Fatalf("deliveries = %+v", got)
	}
}

// TestDeviceNotifierClearsChannelsAWithdrawnAttemptMayHaveReached (2.117
// R15): an announcement that failed once and waits for its retry is
// withdrawn when the list empties, but that attempt may have reached
// someone, so its channel hears the all-clear along with the one the
// announcement reached.
func TestDeviceNotifierClearsChannelsAWithdrawnAttemptMayHaveReached(t *testing.T) {
	w := newWorld(t, "dn-retrying")
	if _, err := w.settings.Set(w.ctx, w.org, devicenotify.Input{Channels: []uuid.UUID{w.chA, w.chB}}); err != nil {
		t.Fatal(err)
	}
	host := w.device(t)
	w.tick(t)
	if got := w.deliveries(t); len(got) != 2 {
		t.Fatalf("announcement = %+v", got)
	}
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET status = 'sent', attempts = 1, sent_at = now() WHERE org_id = $1 AND channel_id = $2`, w.org, w.chA); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `UPDATE notification_deliveries SET attempts = 1 WHERE org_id = $1 AND channel_id = $2`, w.org, w.chB); err != nil {
		t.Fatal(err)
	}
	w.approve(t, host)
	w.tick(t)
	got := w.deliveries(t)
	var cleared []uuid.UUID
	for _, d := range got {
		switch {
		case d.kind == "devices.cleared":
			cleared = append(cleared, d.channel)
		case d.channel == w.chB:
			t.Fatalf("the retrying announcement was not withdrawn: %+v", got)
		}
	}
	slices.SortFunc(cleared, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	want := []uuid.UUID{w.chA, w.chB}
	slices.SortFunc(want, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if !slices.Equal(cleared, want) {
		t.Fatalf("all-clear to %v, want both channels %v (deliveries %+v)", cleared, want, got)
	}
}
