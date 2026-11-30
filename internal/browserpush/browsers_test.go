package browserpush

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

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
	res, err := NewService(st, snd, nil, "https://pulsix.example.com/", nil).Test(context.Background(), uuid.New())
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
		if !errors.Is(err, webpush.ErrRejected) {
			t.Errorf("%v: %v, want ErrRejected", cause, err)
		}
	}
	if rec.unreached != 0 {
		t.Errorf("a policy refusal stamped the push services unreachable %d times", rec.unreached)
	}
}

type recorder struct{ unreached int }

func (r *recorder) Delivered(context.Context, uuid.UUID) error { return nil }
func (r *recorder) Gone(context.Context, uuid.UUID) error      { return nil }
func (r *recorder) Unreached(context.Context) error            { r.unreached++; return nil }
