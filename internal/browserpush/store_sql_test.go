package browserpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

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
	return fixtureOn(t, testdb.Open(t))
}

// fixtureOn is newFixture on an open database, for several organizations
// on one (the failure sweep).
func fixtureOn(t *testing.T, d *db.DB) fixture {
	t.Helper()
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

// service is the fixture's service with the default push hosts and a
// clock that moves a rate window per call, so only the tests about the
// limit meet it.
func (f fixture) service() *Service {
	var mu sync.Mutex
	now := time.Now()
	return NewService(f.store, nil, NewHosts(), nil, "", nil, func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(RateWindow)
		return now
	})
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
			k, err := EnsureKeys(context.Background(), NewSQLStore(f.d), box, rand.Reader, nil)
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

// TestEnsureReplacesAKeyThatDoesNotOpen (fix round 1, F8): a pair sealed
// under another master key is replaced by a new one, and every browser
// subscription goes with the old public key; the new pair then opens.
func TestEnsureReplacesAKeyThatDoesNotOpen(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old, err := EnsureKeys(ctx, f.store, masterBox(1), rand.Reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, s := f.person(t)
	p, auth := browserKeys(t)
	if err := f.service().Register(ctx, u, s, "https://fcm.googleapis.com/fcm/send/old", p, auth, ""); err != nil {
		t.Fatal(err)
	}
	fresh, err := EnsureKeys(ctx, f.store, masterBox(2), rand.Reader, nil)
	if err != nil {
		t.Fatalf("another master key: %v", err)
	}
	if string(fresh.PublicKey()) == string(old.PublicKey()) {
		t.Fatal("the pair was not replaced")
	}
	if st, _ := f.service().Status(ctx, u); len(st.Browsers) != 0 {
		t.Fatalf("browsers bound to the old key survived: %+v", st.Browsers)
	}
	again, err := EnsureKeys(ctx, f.store, masterBox(2), rand.Reader, nil)
	if err != nil || string(again.PublicKey()) != string(fresh.PublicKey()) {
		t.Fatalf("the new pair does not open: %v", err)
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
	svc := f.service()
	a, aSession := f.person(t)
	b, bSession := f.person(t)
	p, auth := browserKeys(t)
	const endpoint = "https://fcm.googleapis.com/fcm/send/send/one"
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
	// Someone who knows the endpoint but not the browser's keys changes
	// nothing (fix round 1, F5), neither another person nor the owner.
	otherKey, _ := browserKeys(t)
	for name, who := range map[string]uuid.UUID{"another person": b, "the owner": a} {
		if err := svc.Register(ctx, who, bSession, endpoint, otherKey, auth, ""); !errors.Is(err, ErrKeysMismatch) {
			t.Errorf("%s with another key: %v, want ErrKeysMismatch", name, err)
		}
		if err := svc.Register(ctx, who, bSession, endpoint, p, base64.RawURLEncoding.EncodeToString([]byte("fedcba9876543210")), ""); !errors.Is(err, ErrKeysMismatch) {
			t.Errorf("%s with another secret: %v, want ErrKeysMismatch", name, err)
		}
	}
	if st, _ := svc.Status(ctx, a); len(st.Browsers) != 1 || st.Browsers[0].ID != first || f.pushes(t) != 1 {
		t.Fatalf("a refused takeover changed something: %+v, %d pushes", st.Browsers, f.pushes(t))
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
	svc := f.service()
	u, s := f.person(t)
	p, auth := browserKeys(t)
	for name, tc := range map[string][3]string{
		"http endpoint":          {"http://push.example.test/x", p, auth},
		"credentials":            {"https://u:p@push.example.test/x", p, auth},
		"no endpoint":            {"", p, auth},
		"a key that is no point": {"https://fcm.googleapis.com/fcm/send/x", base64.RawURLEncoding.EncodeToString(make([]byte, 65)), auth},
		"a short secret":         {"https://fcm.googleapis.com/fcm/send/x", p, base64.RawURLEncoding.EncodeToString([]byte("short"))},
	} {
		if err := svc.Register(ctx, u, s, tc[0], tc[1], tc[2], ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
	for i := range MaxBrowsers {
		if err := svc.Register(ctx, u, s, "https://fcm.googleapis.com/fcm/send/"+uuid.NewString(), p, auth, ""); err != nil {
			t.Fatalf("browser %d: %v", i, err)
		}
	}
	if err := svc.Register(ctx, u, s, "https://fcm.googleapis.com/fcm/send/one-more", p, auth, ""); !errors.Is(err, ErrTooMany) {
		t.Fatalf("browser %d: %v, want ErrTooMany", MaxBrowsers+1, err)
	}
}

// TestConfirmDropsAnotherPersonsBrowser: the confirmation on load binds
// the caller's own browser to the session, never takes one over, and
// drops another person's subscription of the browser (plan R6).
func TestConfirmDropsAnotherPersonsBrowser(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service()
	a, aSession := f.person(t)
	b, bSession := f.person(t)
	p, auth := browserKeys(t)
	const endpoint = "https://fcm.googleapis.com/fcm/send/send/two"
	if err := svc.Register(ctx, a, aSession, endpoint, p, auth, ""); err != nil {
		t.Fatal(err)
	}
	newSession := uuid.Must(uuid.NewV7())
	if own, err := svc.Confirm(ctx, a, newSession, endpoint, p, auth); err != nil || !own {
		t.Fatalf("a's confirm = %v, %v", own, err)
	}
	if st, _ := svc.Status(ctx, a); st.Browsers[0].Session != newSession {
		t.Errorf("not bound to the new session: %+v", st.Browsers[0])
	}
	// Without the browser's keys a confirmation changes nothing (F5).
	wrong, _ := browserKeys(t)
	if own, err := svc.Confirm(ctx, b, bSession, endpoint, wrong, auth); err != nil || own {
		t.Fatalf("b's confirm with another key = %v, %v", own, err)
	}
	if st, _ := svc.Status(ctx, a); len(st.Browsers) != 1 {
		t.Fatal("a confirmation without the keys dropped a's browser")
	}
	if own, err := svc.Confirm(ctx, b, bSession, endpoint, p, auth); err != nil || own {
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
	if _, err := EnsureKeys(ctx, f.store, masterBox(1), rand.Reader, nil); err != nil {
		t.Fatal(err)
	}
	svc := f.service()
	u, s := f.person(t)
	p, auth := browserKeys(t)
	if err := svc.Register(ctx, u, s, "https://fcm.googleapis.com/fcm/send/three", p, auth, ""); err != nil {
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
	if st, _ := svc.Status(ctx, u); !st.Unreachable || !st.Browsers[0].Unreachable {
		t.Error("not stamped unreachable")
	}
	// The notice is the person's own (F2): someone else's card is quiet.
	other, _ := f.person(t)
	if st, _ := svc.Status(ctx, other); st.Unreachable {
		t.Error("another person's card says unreachable")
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

// TestConcurrentRegistrationsEndWithOneBrowser (fix round 1, F6): two
// sessions turning push on for the same new endpoint at once end with
// exactly one subscription, owned by a caller who was told it succeeded.
func TestConcurrentRegistrationsEndWithOneBrowser(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p, auth := browserKeys(t)
	for round := range 5 {
		endpoint := fmt.Sprintf("https://fcm.googleapis.com/fcm/send/race-%d", round)
		type caller struct {
			user uuid.UUID
			err  error
		}
		callers := make([]caller, 4)
		var wg sync.WaitGroup
		for i := range callers {
			u, s := f.person(t)
			callers[i].user = u
			wg.Go(func() { callers[i].err = f.service().Register(ctx, u, s, endpoint, p, auth, "") })
		}
		wg.Wait()
		var owner uuid.UUID
		if err := f.d.Pool().QueryRow(ctx, `SELECT user_id FROM push_subscriptions WHERE endpoint = $1`, endpoint).Scan(&owner); err != nil {
			t.Fatalf("round %d: %v (want exactly one subscription)", round, err)
		}
		for _, c := range callers {
			if c.err != nil && !errors.Is(c.err, ErrConflict) {
				t.Errorf("round %d: %v", round, c.err)
			}
			if c.user == owner && c.err != nil {
				t.Errorf("round %d: the owner was told %v", round, c.err)
			}
		}
	}
}

// TestRefreshKeepsOrTakesTheNames (fix round 2, N2): turning push on again
// takes the browser and system names the User-Agent gives, each on its
// own; a confirmation, which names neither, keeps them.
func TestRefreshKeepsOrTakesTheNames(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service()
	u, s := f.person(t)
	p, auth := browserKeys(t)
	const endpoint = "https://fcm.googleapis.com/fcm/send/names"
	names := func() (string, string) {
		st, err := svc.Status(ctx, u)
		if err != nil || len(st.Browsers) != 1 {
			t.Fatalf("browsers %+v, %v", st.Browsers, err)
		}
		return st.Browsers[0].Browser, st.Browsers[0].System
	}
	if err := svc.Register(ctx, u, s, endpoint, p, auth, "Mozilla/5.0 (X11; Linux x86_64) Firefox/133.0"); err != nil {
		t.Fatal(err)
	}
	if own, err := svc.Confirm(ctx, u, s, endpoint, p, auth); err != nil || !own {
		t.Fatalf("confirm = %v, %v", own, err)
	}
	if b, sys := names(); b != "Firefox" || sys != "Linux" {
		t.Fatalf("after a confirmation: %q, %q", b, sys)
	}
	// A User-Agent naming a system but no known browser keeps the browser
	// and takes the system.
	if err := svc.Register(ctx, u, s, endpoint, p, auth, "Mozilla/5.0 (Windows NT 10.0)"); err != nil {
		t.Fatal(err)
	}
	if b, sys := names(); b != "Firefox" || sys != "Windows" {
		t.Fatalf("after a system-only agent: %q, %q", b, sys)
	}
}
