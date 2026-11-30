package browserpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/webpush"
)

type fixture struct {
	d     *db.DB
	store *SQLStore
	org   uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	d := testdb.Open(t)
	org := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(context.Background(), `INSERT INTO organizations (id, slug, name) VALUES ($1, $2, 'Acme')`, org, org.String()); err != nil {
		t.Fatal(err)
	}
	return fixture{d: d, store: NewSQLStore(d), org: org}
}

// person adds a member of the fixture's organization with one session.
func (f fixture) person(t *testing.T) (user, session uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	user, session = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'p')`, []any{user, user.String() + "@example.test"}},
		{`INSERT INTO org_memberships (org_id, user_id, role) VALUES ($1, $2, 'owner')`, []any{f.org, user}},
		{`INSERT INTO sessions (id, user_id, secret_hash, expires_at) VALUES ($1, $2, '\x01', now() + interval '1 hour')`, []any{session, user}},
	} {
		if _, err := f.d.Pool().Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	return user, session
}

// browserKeys is a browser's subscription keys as the SPA sends them.
func browserKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef"))
}

func masterBox(b byte) *crypto.Box {
	var k [32]byte
	k[0] = b
	return crypto.NewBox(k)
}

// TestEnsureConvergesOnOneKeyPair: managers starting at once end up with
// one stored pair, and every one of them uses it (plan R2).
func TestEnsureConvergesOnOneKeyPair(t *testing.T) {
	f := newFixture(t)
	box := masterBox(1)
	keys := make([][]byte, 8)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() {
			k, err := EnsureKeys(context.Background(), NewSQLStore(f.d), box, rand.Reader)
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = k.PublicKey()
		})
	}
	wg.Wait()
	for i := range keys {
		if string(keys[i]) != string(keys[0]) {
			t.Fatalf("manager %d uses another key pair", i)
		}
	}
	var n int
	if err := f.d.Pool().QueryRow(context.Background(), `SELECT count(*) FROM push_installation`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d stored pairs, %v", n, err)
	}
}

// TestEnsureRefusesAKeyThatDoesNotOpen: a pair sealed under another
// master key (a restore elsewhere) is refused, not replaced.
func TestEnsureRefusesAKeyThatDoesNotOpen(t *testing.T) {
	f := newFixture(t)
	if _, err := EnsureKeys(context.Background(), f.store, masterBox(1), rand.Reader); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureKeys(context.Background(), f.store, masterBox(2), rand.Reader); !errors.Is(err, ErrKeyUnusable) {
		t.Fatalf("another master key: %v, want ErrKeyUnusable", err)
	}
}

// queuePush adds a pending push for user's browser sub.
func (f fixture) queuePush(t *testing.T, user, sub uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := f.d.Pool().Exec(context.Background(), `INSERT INTO personal_notify_pushes (id, org_id, user_id, subscription_id, event) VALUES ($1, $2, $3, $4, 'alert_critical')`,
		id, f.org, user, sub); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f fixture) pushes(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.d.Pool().QueryRow(context.Background(), `SELECT count(*) FROM personal_notify_pushes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRegisterTakesTheBrowserOver: a second person turning push on in the
// same browser takes it over: the first person's row goes with what was
// queued for it, and the new row is the second person's (plan R5).
func TestRegisterTakesTheBrowserOver(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	svc := NewService(f.store, nil, nil, "", nil)
	a, aSession := f.person(t)
	b, bSession := f.person(t)
	p, auth := browserKeys(t)
	const endpoint = "https://push.example.test/send/one"
	if err := svc.Register(ctx, a, aSession, endpoint, p, auth, "Mozilla/5.0 (X11; Linux x86_64) Firefox/133.0"); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, a)
	if err != nil || len(st.Browsers) != 1 || st.Browsers[0].Browser != "Firefox" || st.Browsers[0].System != "Linux" || st.Browsers[0].Session != aSession {
		t.Fatalf("a's browsers: %+v, %v", st.Browsers, err)
	}
	first := st.Browsers[0].ID
	f.queuePush(t, a, first)
	// The same person again keeps the row and refreshes it.
	if err := svc.Register(ctx, a, aSession, endpoint, p, auth, ""); err != nil {
		t.Fatal(err)
	}
	if st, _ := svc.Status(ctx, a); len(st.Browsers) != 1 || st.Browsers[0].ID != first || f.pushes(t) != 1 {
		t.Fatalf("re-registering changed the row: %+v, %d pushes", st.Browsers, f.pushes(t))
	}
	if err := svc.Register(ctx, b, bSession, endpoint, p, auth, ""); err != nil {
		t.Fatal(err)
	}
	if st, _ := svc.Status(ctx, a); len(st.Browsers) != 0 {
		t.Errorf("a still has %+v", st.Browsers)
	}
	if st, _ := svc.Status(ctx, b); len(st.Browsers) != 1 || st.Browsers[0].ID == first {
		t.Errorf("b's browsers: %+v", st.Browsers)
	}
	if n := f.pushes(t); n != 0 {
		t.Errorf("%d pushes queued for a survived the takeover", n)
	}
}

func TestRegisterRefuses(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	svc := NewService(f.store, nil, nil, "", nil)
	u, s := f.person(t)
	p, auth := browserKeys(t)
	for name, tc := range map[string][3]string{
		"http endpoint":          {"http://push.example.test/x", p, auth},
		"credentials":            {"https://u:p@push.example.test/x", p, auth},
		"no endpoint":            {"", p, auth},
		"a key that is no point": {"https://push.example.test/x", base64.RawURLEncoding.EncodeToString(make([]byte, 65)), auth},
		"a short secret":         {"https://push.example.test/x", p, base64.RawURLEncoding.EncodeToString([]byte("short"))},
	} {
		if err := svc.Register(ctx, u, s, tc[0], tc[1], tc[2], ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
	for i := range MaxBrowsers {
		if err := svc.Register(ctx, u, s, "https://push.example.test/"+uuid.NewString(), p, auth, ""); err != nil {
			t.Fatalf("browser %d: %v", i, err)
		}
	}
	if err := svc.Register(ctx, u, s, "https://push.example.test/one-more", p, auth, ""); !errors.Is(err, ErrTooMany) {
		t.Fatalf("browser %d: %v, want ErrTooMany", MaxBrowsers+1, err)
	}
}

// TestConfirmDropsAnotherPersonsBrowser: the confirmation on load binds
// the caller's own browser to the session, never takes one over, and
// drops another person's subscription of the browser (plan R6).
func TestConfirmDropsAnotherPersonsBrowser(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	svc := NewService(f.store, nil, nil, "", nil)
	a, aSession := f.person(t)
	b, bSession := f.person(t)
	p, auth := browserKeys(t)
	const endpoint = "https://push.example.test/send/two"
	if err := svc.Register(ctx, a, aSession, endpoint, p, auth, ""); err != nil {
		t.Fatal(err)
	}
	newSession := uuid.Must(uuid.NewV7())
	if own, err := svc.Confirm(ctx, a, newSession, endpoint); err != nil || !own {
		t.Fatalf("a's confirm = %v, %v", own, err)
	}
	if st, _ := svc.Status(ctx, a); st.Browsers[0].Session != newSession {
		t.Errorf("not bound to the new session: %+v", st.Browsers[0])
	}
	if own, err := svc.Confirm(ctx, b, bSession, endpoint); err != nil || own {
		t.Fatalf("b's confirm = %v, %v", own, err)
	}
	if st, _ := svc.Status(ctx, a); len(st.Browsers) != 0 {
		t.Errorf("a's browser survived b's sign-in: %+v", st.Browsers)
	}
	if st, _ := svc.Status(ctx, b); len(st.Browsers) != 0 {
		t.Errorf("b got the browser without turning push on: %+v", st.Browsers)
	}
	if err := svc.Remove(ctx, b, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing an unknown browser: %v", err)
	}
}

// fakePusher answers every send with err.
type fakePusher struct{ err error }

func (p *fakePusher) Send(context.Context, webpush.Subscription, webpush.Message) error { return p.err }

// TestSenderRecordsOutcomes: a delivery stamps the browser and the push
// services reachable, a gone browser is forgotten with its queued pushes,
// an unreachable push service is stamped (plan R9, R12).
func TestSenderRecordsOutcomes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := EnsureKeys(ctx, f.store, masterBox(1), rand.Reader); err != nil {
		t.Fatal(err)
	}
	svc := NewService(f.store, nil, nil, "", nil)
	u, s := f.person(t)
	p, auth := browserKeys(t)
	if err := svc.Register(ctx, u, s, "https://push.example.test/three", p, auth, ""); err != nil {
		t.Fatal(err)
	}
	st, _ := svc.Status(ctx, u)
	id := st.Browsers[0].ID
	pusher := &fakePusher{}
	sender := NewSender(pusher, f.store, nil)

	pusher.err = webpush.ErrUnreachable
	if err := sender.Send(ctx, id, webpush.Subscription{}, webpush.Message{}); !errors.Is(err, webpush.ErrUnreachable) {
		t.Fatal(err)
	}
	if st, _ := svc.Status(ctx, u); !st.Unreachable {
		t.Error("not stamped unreachable")
	}
	pusher.err = nil
	if err := sender.Send(ctx, id, webpush.Subscription{}, webpush.Message{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := svc.Status(ctx, u); st.Unreachable || st.Browsers[0].LastDeliveredAt == nil {
		t.Errorf("after a delivery: %+v", st)
	}
	f.queuePush(t, u, id)
	pusher.err = webpush.ErrGone
	if err := sender.Send(ctx, id, webpush.Subscription{}, webpush.Message{}); !errors.Is(err, webpush.ErrGone) {
		t.Fatal(err)
	}
	if st, _ := svc.Status(ctx, u); len(st.Browsers) != 0 || f.pushes(t) != 0 {
		t.Errorf("a gone browser stayed: %+v, %d pushes", st.Browsers, f.pushes(t))
	}
}
