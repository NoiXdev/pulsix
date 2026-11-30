package webpush

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// The outcomes of Send besides success. Each error Send returns wraps one.
var (
	// ErrGone: the push service no longer knows the subscription (404,
	// 410); it will never deliver again and should be forgotten.
	ErrGone = errors.New("the browser's subscription is gone")
	// ErrUnreachable: the request did not reach the push service (DNS,
	// connection, TLS, timeout).
	ErrUnreachable = errors.New("the push service could not be reached")
	// ErrTemporary: the push service refused for now (429, 5xx); retry.
	ErrTemporary = errors.New("the push service refused the message for now")
	// ErrRejected: the message or the subscription is not acceptable
	// (another 4xx, a key that is not a point); retrying does not help.
	ErrRejected = errors.New("the push service rejected the message")
)

// Urgency is RFC 8030 §5.3's hint to the push service.
type Urgency string

// The urgencies Pulsix uses.
const (
	UrgencyNormal Urgency = "normal"
	UrgencyHigh   Urgency = "high"
)

// Subscription is what a browser hands out when it subscribes: the push
// service's endpoint and the browser's keys.
type Subscription struct {
	Endpoint string
	// P256dh is the browser's uncompressed P-256 public key (65 bytes).
	P256dh []byte
	// Auth is the browser's 16-byte authentication secret.
	Auth []byte
}

// Message is one notification: the plaintext and the delivery hints.
type Message struct {
	Payload []byte
	// TTL is how long the push service keeps the message for an offline
	// browser; zero means deliver now or never.
	TTL     time.Duration
	Urgency Urgency
	// Topic replaces an undelivered message with the same topic (RFC 8030
	// §5.4); up to 32 base64url characters.
	Topic string
}

// Client sends messages with one installation's keys.
type Client struct {
	http *http.Client
	keys Keys
	sub  string
	now  func() time.Time
	rand io.Reader
}

// NewClient sends through h (the caller's guarded client), signs with
// keys and names sub — the installation's URL — as the contact; nil now
// is time.Now.
func NewClient(h *http.Client, keys Keys, sub string, now func() time.Time) *Client {
	if now == nil {
		now = time.Now
	}
	return &Client{http: h, keys: keys, sub: sub, now: now, rand: rand.Reader}
}

// PublicKey is the installation's public key, the browsers'
// applicationServerKey.
func (c *Client) PublicKey() []byte { return c.keys.PublicKey() }

// Send encrypts m for s and posts it to s's push service.
func (c *Client) Send(ctx context.Context, s Subscription, m Message) error {
	body, err := Encrypt(m.Payload, s.P256dh, s.Auth, c.rand)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRejected, err)
	}
	auth, err := c.keys.header(s.Endpoint, c.sub, c.now())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRejected, withoutURL(err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRejected, withoutURL(err))
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.FormatInt(int64(m.TTL/time.Second), 10))
	req.Header.Set("Authorization", auth)
	if m.Urgency != "" {
		req.Header.Set("Urgency", string(m.Urgency))
	}
	if m.Topic != "" {
		req.Header.Set("Topic", m.Topic)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: push service %s: %w", ErrUnreachable, req.URL.Hostname(), withoutURL(err))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusNotFound || code == http.StatusGone:
		return fmt.Errorf("%w: status %d", ErrGone, code)
	case code == http.StatusTooManyRequests || code >= 500:
		return fmt.Errorf("%w: status %d", ErrTemporary, code)
	default:
		return fmt.Errorf("%w: status %d", ErrRejected, code)
	}
}

// withoutURL drops the URL a *url.Error carries (fix round 1, F1): an
// endpoint is a capability and never reaches a log, a stored error or an
// answer. What failed (the operation and the cause) stays, and the error
// chain below it too.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, withoutURL(ue.Err))
	}
	return err
}
