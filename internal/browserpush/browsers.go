package browserpush

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/locale"
	"github.com/noixdev/pulsix/internal/webpush"
)

// MaxBrowsers is how many browsers one person may turn push on in.
const MaxBrowsers = 20

var (
	// ErrInvalid wraps why a browser's subscription was refused.
	ErrInvalid = errors.New("invalid push subscription")
	// ErrTooMany: the person has MaxBrowsers browsers already.
	ErrTooMany = errors.New("too many browsers")
	// ErrNotFound: no such browser of the person's.
	ErrNotFound = errors.New("not found")
)

// Registration is a browser's subscription as the person turns it on.
type Registration struct {
	Endpoint        string
	P256dh, Auth    []byte
	Browser, System string
}

// Browser is one of the person's browsers as the settings list it.
type Browser struct {
	ID uuid.UUID
	// Session is the session that registered or last confirmed it.
	Session         uuid.UUID
	Browser, System string
	CreatedAt       time.Time
	LastDeliveredAt *time.Time
}

// Target is a browser with what a message to it needs.
type Target struct {
	ID           uuid.UUID
	Endpoint     string
	P256dh, Auth []byte
}

// Store is the service's storage (SQLStore).
type Store interface {
	List(ctx context.Context, user uuid.UUID) ([]Browser, error)
	Targets(ctx context.Context, user uuid.UUID) ([]Target, error)
	Register(ctx context.Context, user, session uuid.UUID, r Registration, newID uuid.UUID) error
	Confirm(ctx context.Context, user, session uuid.UUID, endpoint string) (bool, error)
	Remove(ctx context.Context, user, id uuid.UUID) (bool, error)
	Unreachable(ctx context.Context) (bool, error)
	Language(ctx context.Context, user uuid.UUID) (string, error)
}

// TestSender sends one message to a browser and records its outcome
// (Sender).
type TestSender interface {
	Send(ctx context.Context, id uuid.UUID, sub webpush.Subscription, m webpush.Message) error
}

// Service is the person's side of browser push: their browsers, the
// installation's public key and a test.
type Service struct {
	store     Store
	sender    TestSender
	publicKey []byte
	publicURL string
	newID     func() uuid.UUID
}

// NewService wires the service; publicKey is the installation's (the
// browsers' applicationServerKey), publicURL where a test opens. nil
// newID draws UUIDv7s.
func NewService(store Store, sender TestSender, publicKey []byte, publicURL string, newID func() uuid.UUID) *Service {
	if newID == nil {
		newID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &Service{store: store, sender: sender, publicKey: publicKey, publicURL: strings.TrimRight(publicURL, "/"), newID: newID}
}

// Status is what the person's push card shows.
type Status struct {
	PublicKey   []byte
	Unreachable bool
	Browsers    []Browser
}

// Status is user's browsers and whether the push services were
// unreachable at the latest attempt.
func (s *Service) Status(ctx context.Context, user uuid.UUID) (Status, error) {
	bs, err := s.store.List(ctx, user)
	if err != nil {
		return Status{}, err
	}
	un, err := s.store.Unreachable(ctx)
	if err != nil {
		return Status{}, err
	}
	return Status{PublicKey: s.publicKey, Unreachable: un, Browsers: bs}, nil
}

// Register turns push on in the caller's browser: endpoint and the
// browser's keys as PushSubscription.toJSON gives them (base64url),
// userAgent naming the browser. The browser is bound to session and taken
// over from anyone else who had it (plan R5); nothing in the matrix is
// written (R17).
func (s *Service) Register(ctx context.Context, user, session uuid.UUID, endpoint, p256dh, auth, userAgent string) error {
	r, err := registration(endpoint, p256dh, auth)
	if err != nil {
		return err
	}
	r.Browser, r.System = browserOf(userAgent)
	return s.store.Register(ctx, user, session, r, s.newID())
}

// Confirm binds the caller's browser at endpoint to session, as the SPA
// does on every load, and reports whether it is the caller's; another
// person's subscription of the browser is dropped (plan R6).
func (s *Service) Confirm(ctx context.Context, user, session uuid.UUID, endpoint string) (bool, error) {
	if endpoint == "" {
		return false, fmt.Errorf("%w: no endpoint", ErrInvalid)
	}
	return s.store.Confirm(ctx, user, session, endpoint)
}

// Remove turns push off for one of user's browsers.
func (s *Service) Remove(ctx context.Context, user, id uuid.UUID) error {
	ok, err := s.store.Remove(ctx, user, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// TestResult is what a test notification did.
type TestResult struct {
	Delivered, Removed, Failed int
	// Unreachable: at least one push service could not be reached.
	Unreachable bool
}

// testTexts is the test notification's line per language.
var testTexts = map[string]string{
	locale.EN: "Notifications from Pulsix reach this browser.",
	locale.DE: "Benachrichtigungen von Pulsix erreichen diesen Browser.",
}

// Test sends a test notification to every browser of user at once, not
// queued (plan R16), in the person's language.
func (s *Service) Test(ctx context.Context, user uuid.UUID) (TestResult, error) {
	ts, err := s.store.Targets(ctx, user)
	if err != nil {
		return TestResult{}, err
	}
	if len(ts) == 0 {
		return TestResult{}, nil
	}
	lang, err := s.store.Language(ctx, user)
	if err != nil {
		return TestResult{}, err
	}
	body, ok := testTexts[lang]
	if !ok {
		body = testTexts[locale.EN]
	}
	m := webpush.Message{
		Payload: webpush.Notification{Title: "Pulsix", Body: body, URL: s.publicURL + "/account/notifications", Tag: "pulsix-test"}.Payload(),
		TTL:     time.Minute, Urgency: webpush.UrgencyHigh,
	}
	var res TestResult
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, t := range ts {
		wg.Go(func() {
			err := s.sender.Send(ctx, t.ID, webpush.Subscription{Endpoint: t.Endpoint, P256dh: t.P256dh, Auth: t.Auth}, m)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				res.Delivered++
			case errors.Is(err, webpush.ErrGone):
				res.Removed++
			default:
				res.Failed++
				res.Unreachable = res.Unreachable || errors.Is(err, webpush.ErrUnreachable)
			}
		})
	}
	wg.Wait()
	return res, nil
}

// registration checks what the browser handed out (plan R4): an https
// endpoint without credentials, at most 1024 bytes; a P-256 public key;
// a 16-byte secret.
func registration(endpoint, p256dh, auth string) (Registration, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(endpoint) > 1024 {
		return Registration{}, fmt.Errorf("%w: the endpoint must be an https URL of at most 1024 bytes", ErrInvalid)
	}
	key, err := decode64(p256dh)
	if err != nil {
		return Registration{}, fmt.Errorf("%w: the browser's key is not base64url", ErrInvalid)
	}
	if _, err := ecdh.P256().NewPublicKey(key); err != nil {
		return Registration{}, fmt.Errorf("%w: the browser's key is not a P-256 point", ErrInvalid)
	}
	secret, err := decode64(auth)
	if err != nil || len(secret) != 16 {
		return Registration{}, fmt.Errorf("%w: the browser's secret must be 16 bytes", ErrInvalid)
	}
	return Registration{Endpoint: endpoint, P256dh: key, Auth: secret}, nil
}

// decode64 reads base64url with or without padding.
func decode64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
