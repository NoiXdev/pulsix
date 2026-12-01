package statussubs

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
)

var bg = context.Background()

// clock is a settable clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// mailCheck answers Configured with ok.
type mailCheck struct{ ok bool }

func (m mailCheck) Configured(context.Context) (bool, error) { return m.ok, nil }

// sent is one mail a fakeSender took.
type sent struct {
	to, subject, body string
	headers           []mail.Header
}

// fakeSender records mails, failing with err when set.
type fakeSender struct {
	mu   sync.Mutex
	err  error
	sent []sent
}

func (f *fakeSender) SendWithHeaders(_ context.Context, to, subject, body string, headers []mail.Header) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, sent{to, subject, body, headers})
	return nil
}

func (f *fakeSender) take() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

// world is one organization with one subscribable page on a test database.
type world struct {
	d      *db.DB
	org    uuid.UUID
	ctx    context.Context
	page   uuid.UUID
	slug   string
	clock  *clock
	store  *SQLStore
	keys   Keys
	svc    *Service
	maint  *maintenance.Service
	round  *Round
	sender *fakeSender
	disp   *Dispatcher
	addr   statuspages.Addresses
}

func newWorld(t *testing.T, slug string) *world {
	t.Helper()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: "Org " + slug})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{d: d, org: org.ID, ctx: db.WithOrgScope(bg, org.ID), slug: slug, clock: &clock{t: time.Now().UTC().Truncate(time.Second)}}
	w.page = w.newPage(t, slug, true, true)
	// The page could send long before any event a test makes (fix
	// round 1, M2, is tested on its own).
	w.exec(t, `UPDATE status_pages SET subscriptions_since = now() - interval '1 hour' WHERE id = $1`, w.page)
	w.store = NewSQLStore(d)
	w.keys = DeriveKeys([32]byte{9})
	w.addr = statuspages.Addresses{BaseURL: "https://status.example.test"}
	w.svc = NewService(Deps{Store: w.store, Keys: w.keys, Mail: mailCheck{true}, Addresses: w.addr, Now: w.clock.Now})
	w.maint = maintenance.NewService(maintenance.NewSQLStore(d), nil, w.clock.Now, nil, nil)
	w.round = NewRound(w.store, w.maint, nil, w.clock.Now, nil)
	w.sender = &fakeSender{}
	w.disp = NewDispatcher(w.store, w.maint, w.sender, w.keys, w.addr, nil)
	return w
}

func (w *world) newPage(t *testing.T, slug string, published, enabled bool) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO status_pages (id, org_id, slug, name, published, language, timezone, subscriptions_enabled)
		VALUES ($1, $2, $3, $4, $5, 'en', 'Europe/Berlin', $6)`, id, w.org, slug, "Status "+slug, published, enabled); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.d.Pool().Exec(bg, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (w *world) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := w.d.Pool().QueryRow(bg, sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// subscribe subscribes address on the world's page and answers its row id
// and nonce.
func (w *world) subscribe(t *testing.T, address string) (uuid.UUID, []byte) {
	t.Helper()
	if err := w.svc.Subscribe(bg, Target{Slug: w.slug}, address); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	var nonce []byte
	if err := w.d.Pool().QueryRow(bg, `SELECT id, nonce FROM status_page_subscribers WHERE page_id = $1 AND lower(email) = lower($2)`, w.page, address).Scan(&id, &nonce); err != nil {
		t.Fatal(err)
	}
	return id, nonce
}

// confirmed subscribes and confirms address, dropping its confirmation mail.
func (w *world) confirmed(t *testing.T, address string) uuid.UUID {
	t.Helper()
	id, nonce := w.subscribe(t, address)
	if _, ok, err := w.svc.Confirm(bg, w.keys.ConfirmToken(id, nonce)); err != nil || !ok {
		t.Fatalf("Confirm = %v, %v", ok, err)
	}
	w.exec(t, `DELETE FROM status_page_mails WHERE subscriber_id = $1`, id)
	return id
}

// incident opens an incident on the page with its first update at at.
func (w *world) incident(t *testing.T, title string, at time.Time) (uuid.UUID, uuid.UUID) {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	w.exec(t, `INSERT INTO incidents (id, org_id, title, status, impact, created_at, updated_at) VALUES ($1, $2, $3, 'investigating', 'outage', $4, $4)`, id, w.org, title, at)
	// Linked when it is opened, like the incident service does, in the
	// database's time.
	w.exec(t, `INSERT INTO incident_pages (org_id, incident_id, page_id) VALUES ($1, $2, $3)`, w.org, id, w.page)
	return id, w.update(t, id, "investigating", "We are **looking** into it.", at)
}

// update posts an incident update at at.
func (w *world) update(t *testing.T, incident uuid.UUID, status, body string, at time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	w.exec(t, `INSERT INTO incident_updates (id, org_id, incident_id, status, body, created_at) VALUES ($1, $2, $3, $4, $5, $6)`, id, w.org, incident, status, body, at)
	return id
}

// window adds a public one-off window on the page.
func (w *world) window(t *testing.T, title string, start, end time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	w.exec(t, `INSERT INTO maintenance_windows (id, org_id, name, target_kind, starts_at, ends_at, visibility, public_title, public_text)
		VALUES ($1, $2, $3, 'org', $4, $5, 'public', $3, 'Short breaks.')`, id, w.org, title, start, end)
	w.exec(t, `INSERT INTO maintenance_window_pages (org_id, window_id, page_id) VALUES ($1, $2, $3)`, w.org, id, w.page)
	return id
}

// due makes every pending mail due now.
func (w *world) due(t *testing.T) {
	t.Helper()
	w.exec(t, `UPDATE status_page_mails SET due_at = now() - interval '1 second' WHERE status = 'pending'`)
}

func (w *world) tick(t *testing.T) {
	t.Helper()
	if err := w.round.Tick(bg); err != nil {
		t.Fatal(err)
	}
}
