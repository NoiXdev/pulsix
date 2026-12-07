package statusweb

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/statussubs"
)

var errSubsDown = errors.New("subscriptions down")

// failingSubs is fakeSubs whose writes answer the error set for them.
type failingSubs struct {
	*fakeSubs
	subscribeErr, unsubscribeErr, confirmErr error
}

func (f *failingSubs) Subscribe(ctx context.Context, t statussubs.Target, address string) error {
	if f.subscribeErr != nil {
		return f.subscribeErr
	}
	return f.fakeSubs.Subscribe(ctx, t, address)
}

func (f *failingSubs) Unsubscribe(ctx context.Context, token string) (bool, error) {
	if f.unsubscribeErr != nil {
		return false, f.unsubscribeErr
	}
	return f.fakeSubs.Unsubscribe(ctx, token)
}

func (f *failingSubs) Confirm(ctx context.Context, token string) (string, bool, error) {
	if f.confirmErr != nil {
		return "", false, f.confirmErr
	}
	return f.fakeSubs.Confirm(ctx, token)
}

// TestSubscribeAndLinksWhenTheSubscriptionsFail: a subscription the
// service refuses as not found answers like a page that is not there; one
// it fails answers 500 without the address; a failing unsubscribe or
// confirmation answers 500; a stale confirmation link says so; a body
// that is not a form is a bad address.
func TestSubscribeAndLinksWhenTheSubscriptionsFail(t *testing.T) {
	w := &world{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), pages: acme()}
	w.pages.page.Subscribe = true
	subs := &failingSubs{fakeSubs: &fakeSubs{}}
	w.h = New(Deps{Pages: w.pages, Subscriptions: subs, Clock: func() time.Time { return w.now }})

	subs.subscribeErr = statussubs.ErrNotFound
	if rec := w.post("/status/acme", "email=a%40example.com", "192.0.2.1"); rec.Code != http.StatusNotFound {
		t.Fatalf("not found = %d", rec.Code)
	}
	subs.subscribeErr = errSubsDown
	rec := w.post("/status/acme", "email=b%40example.com", "192.0.2.2")
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "b@example.com") {
		t.Fatalf("failed subscribe = %d: %s", rec.Code, rec.Body.String())
	}
	subs.subscribeErr = nil
	if rec := w.post("/status/acme", "email=%zz", "192.0.2.3"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a body that is not a form = %d", rec.Code)
	}

	subs.unsubscribeErr = errSubsDown
	if rec := w.post("/status/acme/unsubscribe?t=tok-1", "", "192.0.2.4"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed unsubscribe = %d", rec.Code)
	}
	subs.confirmErr = errSubsDown
	if rec := w.post("/status/acme/confirm?t=tok-2", "", "192.0.2.5"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed confirm = %d", rec.Code)
	}
	subs.confirmErr = nil
	rec = w.post("/status/acme/confirm?t=tok-3", "", "192.0.2.6", "Accept-Language", "en")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "This link is no longer valid") {
		t.Fatalf("stale confirmation = %d: %s", rec.Code, rec.Body.String())
	}
}

// TestLinksWithoutSubscriptions: an instance without subscriptions has no
// confirmation or unsubscribe links.
func TestLinksWithoutSubscriptions(t *testing.T) {
	w := &world{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), pages: acme()}
	w.h = New(Deps{Pages: w.pages, Clock: func() time.Time { return w.now }})
	for _, target := range []string{"/status/acme/confirm?t=x", "/status/acme/unsubscribe?t=x"} {
		if rec := w.post(target, "", "192.0.2.7"); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", target, rec.Code)
		}
	}
}
