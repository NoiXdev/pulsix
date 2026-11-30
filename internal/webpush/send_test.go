package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// receiver is a push service and a browser in one: it records the request
// and decrypts the body with the browser's key.
type receiver struct {
	ua     *ecdh.PrivateKey
	auth   []byte
	status int
	got    *http.Request
	plain  []byte
}

func newReceiver(t *testing.T, status int) (*receiver, *httptest.Server) {
	t.Helper()
	ua, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{ua: ua, auth: []byte("0123456789abcdef"), status: status}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.got = req
		body, _ := io.ReadAll(req.Body)
		if p, err := Decrypt(body, r.ua, r.auth); err == nil {
			r.plain = p
		}
		w.WriteHeader(r.status)
	}))
	t.Cleanup(srv.Close)
	return r, srv
}

func (r *receiver) subscription(endpoint string) Subscription {
	return Subscription{Endpoint: endpoint, P256dh: r.ua.PublicKey().Bytes(), Auth: r.auth}
}

func TestSendDeliversAnEncryptedMessage(t *testing.T) {
	k, _ := GenerateKeys(rand.Reader)
	rcv, srv := newReceiver(t, http.StatusCreated)
	c := NewClient(srv.Client(), k, "https://pulsix.example.com", time.Now)
	err := c.Send(context.Background(), rcv.subscription(srv.URL+"/push/abc"), Message{
		Payload: []byte(`{"title":"Acme"}`), TTL: time.Hour, Urgency: UrgencyHigh, Topic: "acme-critical",
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(rcv.plain) != `{"title":"Acme"}` {
		t.Errorf("the browser decrypted %q", rcv.plain)
	}
	h := rcv.got.Header
	for k, want := range map[string]string{
		"Content-Encoding": "aes128gcm", "Content-Type": "application/octet-stream", "Ttl": "3600",
		"Urgency": "high", "Topic": "acme-critical",
	} {
		if got := h.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if !strings.HasPrefix(h.Get("Authorization"), "vapid t=") || rcv.got.URL.Path != "/push/abc" || rcv.got.Method != http.MethodPost {
		t.Errorf("request %s %s, Authorization %q", rcv.got.Method, rcv.got.URL.Path, h.Get("Authorization"))
	}
}

func TestSendClassifies(t *testing.T) {
	k, _ := GenerateKeys(rand.Reader)
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusOK, nil}, {http.StatusAccepted, nil},
		{http.StatusGone, ErrGone}, {http.StatusNotFound, ErrGone},
		{http.StatusTooManyRequests, ErrTemporary}, {http.StatusBadGateway, ErrTemporary},
		{http.StatusBadRequest, ErrRejected}, {http.StatusForbidden, ErrRejected}, {http.StatusRequestEntityTooLarge, ErrRejected},
	} {
		rcv, srv := newReceiver(t, tc.status)
		err := NewClient(srv.Client(), k, "", time.Now).Send(context.Background(), rcv.subscription(srv.URL), Message{Payload: []byte("x")})
		if !errors.Is(err, tc.want) || (tc.want == nil) != (err == nil) {
			t.Errorf("status %d: %v, want %v", tc.status, err, tc.want)
		}
	}
	// Nothing listens: the push service cannot be reached.
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	rcv, _ := newReceiver(t, http.StatusCreated)
	err := NewClient(srv.Client(), k, "", time.Now).Send(context.Background(), rcv.subscription(url), Message{Payload: []byte("x")})
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("closed server: %v, want ErrUnreachable", err)
	}
	// A key that is no point fails before any request.
	err = NewClient(srv.Client(), k, "", time.Now).Send(context.Background(), Subscription{Endpoint: url, P256dh: make([]byte, 65), Auth: make([]byte, 16)}, Message{})
	if !errors.Is(err, ErrRejected) {
		t.Errorf("bad key: %v, want ErrRejected", err)
	}
}
