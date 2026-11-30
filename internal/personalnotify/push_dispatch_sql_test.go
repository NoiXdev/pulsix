package personalnotify

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/browserpush"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/webpush"
)

// pushFake answers every send with err and records what it sent.
type pushFake struct {
	mu   sync.Mutex
	err  error
	sent []webpush.Notification
}

func (p *pushFake) Send(_ context.Context, _ uuid.UUID, _ webpush.Subscription, m webpush.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	var n webpush.Notification
	if err := json.Unmarshal(m.Payload, &n); err != nil {
		return err
	}
	p.sent = append(p.sent, n)
	return nil
}

// queuePush inserts a due push for user's browser in w's organization.
func (w *world) queuePush(user, browser uuid.UUID, event notifyprefs.Event, subject string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO personal_notify_pushes (id, org_id, user_id, subscription_id, event, subject, link) VALUES ($1, $2, $3, $4, $5, $6::jsonb, 'alerts?host=h')`,
		id, w.org, user, browser, string(event), subject)
	return id
}

func (w *world) pushState(t *testing.T, id uuid.UUID) (status string, attempts int) {
	t.Helper()
	if err := w.d.Pool().QueryRow(bg, `SELECT status, attempts FROM personal_notify_pushes WHERE id = $1`, id).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	return status, attempts
}

func newPushDispatcher(w *world, s PushSender) *PushDispatcher {
	return NewPushDispatcher(NewPushSQLStore(w.d), NewPushPrefs(notifyprefs.NewSQLStore(w.d), w.groups), s, "https://pulsix.example.test", nil)
}

func (w *world) dispatchPushes(t *testing.T, d *PushDispatcher) {
	t.Helper()
	if _, err := d.Tick(bg); err != nil {
		t.Fatal(err)
	}
}

// TestPushDispatcherSendsAnEncryptedNotification: a due push reaches the
// browser's push service encrypted for the browser; it decrypts to the
// organization, the line in the person's language and a link, nothing
// more; the row and the browser record it.
func TestPushDispatcherSendsAnEncryptedNotification(t *testing.T) {
	w := newWorld(t, "pushsend")
	w.exec(`UPDATE users SET locale = 'de' WHERE id = $1`, w.viewer)
	ua, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := []byte("0123456789abcdef")
	var mu sync.Mutex
	var got []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		plain, err := webpush.Decrypt(body, ua, auth)
		mu.Lock()
		got = plain
		mu.Unlock()
		if err != nil {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		rw.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	browser := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth) VALUES ($1, $2, $3, $4, $5)`,
		browser, w.viewer, srv.URL+"/push/1", ua.PublicKey().Bytes(), auth)
	id := w.queuePush(w.viewer, browser, notifyprefs.EventAlertCritical, `{"host": "web-1", "check": "cpu"}`)

	keys, err := webpush.GenerateKeys(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sender := browserpush.NewSender(webpush.NewClient(srv.Client(), keys, "https://pulsix.example.test", nil), browserpush.NewSQLStore(w.d), nil)
	w.dispatchPushes(t, newPushDispatcher(w, sender))
	mu.Lock()
	defer mu.Unlock()
	var n map[string]string
	if err := json.Unmarshal(got, &n); err != nil {
		t.Fatalf("payload %q: %v", got, err)
	}
	want := map[string]string{"title": "Org pushsend", "body": "Kritisch: cpu auf web-1", "url": "https://pulsix.example.test/o/pushsend/alerts?host=h"}
	if len(n) != len(want) {
		t.Fatalf("payload %v, want exactly %v", n, want)
	}
	for k, v := range want {
		if n[k] != v {
			t.Errorf("%s = %q, want %q", k, n[k], v)
		}
	}
	if st, a := w.pushState(t, id); st != "sent" || a != 1 {
		t.Errorf("row %s/%d", st, a)
	}
	if n := w.count(`SELECT count(*) FROM push_subscriptions WHERE id = $1 AND last_delivered_at IS NOT NULL`, browser); n != 1 {
		t.Error("the browser's last delivery was not recorded")
	}
}

// TestPushDispatcherOutcomes (R9): a temporary refusal or an unreachable
// push service is retried on the outbox's backoff up to its cap; a
// rejection fails at once.
func TestPushDispatcherOutcomes(t *testing.T) {
	w := newWorld(t, "pushout")
	b := w.browser(w.viewer)
	s := &pushFake{err: webpush.ErrUnreachable}
	d := newPushDispatcher(w, s)
	retrying := w.queuePush(w.viewer, b, notifyprefs.EventAlertCritical, `{}`)
	w.dispatchPushes(t, d)
	if st, n := w.pushState(t, retrying); st != "pending" || n != 1 {
		t.Fatalf("after an unreachable push service: %s/%d", st, n)
	}
	s.err = webpush.ErrTemporary
	for range notify.MaxAttempts - 1 {
		w.exec(`UPDATE personal_notify_pushes SET due_at = now() WHERE id = $1`, retrying)
		w.dispatchPushes(t, d)
	}
	if st, n := w.pushState(t, retrying); st != "failed" || n != notify.MaxAttempts {
		t.Fatalf("after %d failures: %s/%d", notify.MaxAttempts, st, n)
	}
	s.err = webpush.ErrRejected
	rejected := w.queuePush(w.viewer, b, notifyprefs.EventAlertCritical, `{}`)
	w.dispatchPushes(t, d)
	if st, n := w.pushState(t, rejected); st != "failed" || n != 1 {
		t.Fatalf("rejected: %s/%d", st, n)
	}
}

// TestPushDispatcherJudgesAgain (R8): before every attempt the recipient
// and the person's push cell are judged again.
func TestPushDispatcherJudgesAgain(t *testing.T) {
	w := newWorld(t, "pushjudge")
	vb, ob := w.browser(w.viewer), w.browser(w.operator)
	demoted := w.queuePush(w.operator, ob, notifyprefs.EventRunRequestWaiting, `{"template": "deploy"}`)
	w.exec(`UPDATE org_memberships SET role = 'viewer' WHERE org_id = $1 AND user_id = $2`, w.org, w.operator)
	unwanted := w.queuePush(w.viewer, vb, notifyprefs.EventAlertCritical, `{}`)
	w.setKind(t, w.viewer, notifyprefs.EventAlertCritical, notifyprefs.KindPush, notifyprefs.ValueOff)
	s := &pushFake{}
	w.dispatchPushes(t, newPushDispatcher(w, s))
	if st, _ := w.pushState(t, demoted); st != "skipped" {
		t.Errorf("demoted: %s", st)
	}
	if st, _ := w.pushState(t, unwanted); st != "cancelled" {
		t.Errorf("turned off: %s", st)
	}
	if len(s.sent) != 0 {
		t.Errorf("sent %+v", s.sent)
	}
}

// TestPushLogIsThePersonsOwn (R18): the log lists the person's pushes with
// their browser, only about what the role still allows, without error
// text; a push not sent yet shows the line it would be sent with.
func TestPushLogIsThePersonsOwn(t *testing.T) {
	w := newWorld(t, "pushlog")
	vb, ob := w.browser(w.viewer), w.browser(w.operator)
	w.exec(`UPDATE push_subscriptions SET browser = 'Firefox', system = 'Linux' WHERE id = $1`, vb)
	w.queuePush(w.viewer, vb, notifyprefs.EventAlertCritical, `{"host": "web-1", "check": "cpu"}`)
	w.queuePush(w.viewer, vb, notifyprefs.EventRunRequestWaiting, `{"template": "deploy"}`)
	w.queuePush(w.operator, ob, notifyprefs.EventAlertCritical, `{}`)
	got, err := NewPushLog(NewSQLStore(w.d)).Recent(bg, w.viewer)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Text != "Critical: cpu on web-1" || got[0].Browser != "Firefox" || got[0].System != "Linux" || got[0].Status != "pending" {
		t.Fatalf("viewer's log %+v, want only the critical alert (a viewer may not approve runs)", got)
	}
}

// TestPushFailuresNeverStoreOrLogTheEndpoint (4.44c fix round 1, F1): an
// endpoint is a capability; a push service that cannot be reached leaves
// no endpoint path in the stored error or in the log.
func TestPushFailuresNeverStoreOrLogTheEndpoint(t *testing.T) {
	w := newWorld(t, "pushsecret")
	closed := httptest.NewTLSServer(http.NotFoundHandler())
	endpoint := closed.URL + "/push/SECRET-ENDPOINT-TOKEN"
	client := closed.Client()
	closed.Close()
	browser := uuid.Must(uuid.NewV7())
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	w.exec(`INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth) VALUES ($1, $2, $3, $4, $5)`,
		browser, w.viewer, endpoint, ua.PublicKey().Bytes(), []byte("0123456789abcdef"))
	id := w.queuePush(w.viewer, browser, notifyprefs.EventAlertCritical, `{}`)
	keys, _ := webpush.GenerateKeys(rand.Reader)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sender := browserpush.NewSender(webpush.NewClient(client, keys, "", nil), browserpush.NewSQLStore(w.d), log)
	d := NewPushDispatcher(NewPushSQLStore(w.d), NewPushPrefs(notifyprefs.NewSQLStore(w.d), w.groups), sender, "https://pulsix.example.test", log)
	w.dispatchPushes(t, d)
	var lastError string
	if err := w.d.Pool().QueryRow(bg, `SELECT last_error FROM personal_notify_pushes WHERE id = $1`, id).Scan(&lastError); err != nil {
		t.Fatal(err)
	}
	if lastError == "" || strings.Contains(lastError, "SECRET-ENDPOINT-TOKEN") {
		t.Errorf("stored error %q", lastError)
	}
	if !strings.Contains(logs.String(), "personal push not sent") || strings.Contains(logs.String(), "SECRET-ENDPOINT-TOKEN") {
		t.Errorf("log:\n%s", logs.String())
	}
}
