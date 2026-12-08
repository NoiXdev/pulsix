package notify_test

import (
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/notify"
)

// nthFailingBox seals like fakeBox until its nth seal, which fails.
type nthFailingBox struct {
	mu    sync.Mutex
	n, at int
}

func (b *nthFailingBox) SealAAD(plain, aad []byte) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at++
	if b.at == b.n {
		return nil, errors.New("sealer down")
	}
	return fakeBox{}.SealAAD(plain, aad)
}

func (b *nthFailingBox) OpenAAD(sealed, aad []byte) ([]byte, error) {
	return fakeBox{}.OpenAAD(sealed, aad)
}

// TestChannelConfigRefusals: an e-mail channel given webhook settings,
// more headers than a channel holds, a stored webhook config that no
// longer reads and a value the box cannot seal each refuse the save.
func TestChannelConfigRefusals(t *testing.T) {
	w := newWorld(t)
	email := notify.Input{Kind: notify.KindEmail, Name: "ops", Enabled: true, Email: &notify.EmailConfig{Recipients: []string{"ops@example.test"}},
		Webhook: &notify.WebhookInput{URL: str("https://hooks.example.test/x")}}
	if _, err := w.svc.CreateChannel(ctx, w.org, w.actor, email); !errors.Is(err, notify.ErrInvalidInput) || !strings.Contains(err.Error(), "takes no webhook settings") {
		t.Fatalf("e-mail with webhook settings = %v", err)
	}

	many := webhookInput("many")
	for i := range 21 {
		many.Webhook.Headers = append(many.Webhook.Headers, notify.HeaderInput{Name: "X-H" + strconv.Itoa(i), Value: str("v")})
	}
	if _, err := w.svc.CreateChannel(ctx, w.org, w.actor, many); !errors.Is(err, notify.ErrInvalidInput) || !strings.Contains(err.Error(), "at most 20 headers") {
		t.Fatalf("too many headers = %v", err)
	}

	c, err := w.svc.CreateChannel(ctx, w.org, w.actor, webhookInput("hook"))
	if err != nil {
		t.Fatal(err)
	}
	broken := w.channels.byID[c.ID]
	broken.Config = []byte("{")
	w.channels.byID[c.ID] = broken
	if _, err := w.svc.UpdateChannel(ctx, w.org, c.ID, c.Revision, webhookInput("hook")); err == nil || !strings.Contains(err.Error(), "decode stored webhook channel") {
		t.Fatalf("update over an unreadable config = %v", err)
	}

	// The URL is sealed first, then each header, then the signing secret.
	for n, want := range map[int]string{2: "seal header value", 3: "seal signing secret"} {
		svc := notify.NewService(notify.Deps{Channels: newFakeChannels(), Box: &nthFailingBox{n: n}, Mail: w.mail,
			Now: func() time.Time { return time.Date(2026, 9, 22, 8, 0, 0, 0, time.UTC) }, Rand: rand.Reader})
		if _, err := svc.CreateChannel(ctx, w.org, w.actor, webhookInput("sealed")); err == nil || !strings.Contains(err.Error(), want+": sealer down") {
			t.Errorf("a failing seal at %d = %v, want %q", n, err, want)
		}
	}
}
