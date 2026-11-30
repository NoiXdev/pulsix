package browserpush

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/outbound"
	"github.com/noixdev/pulsix/internal/webpush"
)

// memStore is a Store over two fixed browsers.
type memStore struct {
	Store
	targets []Target
	lang    string
}

func (m *memStore) Targets(context.Context, uuid.UUID) ([]Target, error) { return m.targets, nil }
func (m *memStore) Language(context.Context, uuid.UUID) (string, error)  { return m.lang, nil }

// answering sends with a fixed answer per endpoint and records the
// messages.
type answering struct {
	mu      sync.Mutex
	answers map[string]error
	got     []webpush.Message
}

func (a *answering) Send(_ context.Context, _ uuid.UUID, s webpush.Subscription, m webpush.Message) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, m)
	return a.answers[s.Endpoint]
}

func TestTestNotification(t *testing.T) {
	st := &memStore{lang: "de", targets: []Target{{ID: uuid.New(), Endpoint: "a"}, {ID: uuid.New(), Endpoint: "b"}, {ID: uuid.New(), Endpoint: "c"}}}
	snd := &answering{answers: map[string]error{"b": webpush.ErrGone, "c": webpush.ErrUnreachable}}
	res, err := NewService(st, snd, NewHosts(), nil, "https://pulsix.example.com/", nil, nil).Test(context.Background(), uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if res != (TestResult{Delivered: 1, Removed: 1, Failed: 1, Unreachable: true}) {
		t.Errorf("result %+v", res)
	}
	var n webpush.Notification
	if err := json.Unmarshal(snd.got[0].Payload, &n); err != nil {
		t.Fatal(err)
	}
	if n.URL != "https://pulsix.example.com/account/notifications" || n.Body != testTexts["de"] || n.Title != "Pulsix" {
		t.Errorf("notification %+v", n)
	}
}

// TestSenderTreatsAPolicyRefusalAsRejected: an endpoint the outbound
// policy refuses is the subscription's fault, not the push services'.
func TestSenderTreatsAPolicyRefusalAsRejected(t *testing.T) {
	rec := &recorder{}
	for _, cause := range []error{outbound.ErrBlocked, outbound.ErrRedirect} {
		err := NewSender(&fakePusher{err: errors.Join(webpush.ErrUnreachable, cause)}, rec, nil).Send(context.Background(), uuid.New(), webpush.Subscription{}, webpush.Message{})
		if !errors.Is(err, webpush.ErrRejected) || errors.Is(err, webpush.ErrUnreachable) {
			t.Errorf("%v: %v, want ErrRejected and not ErrUnreachable", cause, err)
		}
		if cause == outbound.ErrBlocked && !strings.Contains(err.Error(), "this address is not allowed") {
			t.Errorf("a policy refusal reads %q", err)
		}
	}
	if rec.unreached != 0 {
		t.Errorf("a policy refusal stamped the push services unreachable %d times", rec.unreached)
	}
}

type recorder struct{ unreached int }

func (r *recorder) Delivered(context.Context, uuid.UUID) error { return nil }
func (r *recorder) Gone(context.Context, uuid.UUID) error      { return nil }
func (r *recorder) Unreached(context.Context, uuid.UUID) error { r.unreached++; return nil }

// TestSenderSendsOnlyToPushServices (F2): a browser whose endpoint is not
// at an allowed push service is refused unsent.
func TestSenderSendsOnlyToPushServices(t *testing.T) {
	p := &fakePusher{}
	s := NewSender(p, &recorder{}, nil).OnlyTo(NewHosts())
	sent := 0
	for endpoint, ok := range map[string]bool{"https://fcm.googleapis.com/fcm/send/x": true, "https://evil.example/x": false} {
		err := s.Send(context.Background(), uuid.New(), webpush.Subscription{Endpoint: endpoint}, webpush.Message{})
		if ok != (err == nil) {
			t.Errorf("%s: %v", endpoint, err)
		}
		if err == nil {
			sent++
		}
	}
	if sent != 1 {
		t.Errorf("sent %d", sent)
	}
}

// TestRateLimit (F2): a person may turn browsers on or test RateLimit
// times per RateWindow; others are not affected.
func TestRateLimit(t *testing.T) {
	now := time.Now()
	st := &memStore{lang: "en"}
	svc := NewService(st, &answering{}, NewHosts(), nil, "", nil, func() time.Time { return now })
	u := uuid.New()
	for i := range RateLimit {
		if _, err := svc.Test(context.Background(), u); err != nil {
			t.Fatalf("test %d: %v", i, err)
		}
	}
	if _, err := svc.Test(context.Background(), u); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("test %d: %v, want ErrRateLimited", RateLimit+1, err)
	}
	if _, err := svc.Test(context.Background(), uuid.New()); err != nil {
		t.Fatalf("another person: %v", err)
	}
	now = now.Add(RateWindow)
	if _, err := svc.Test(context.Background(), u); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}
