package personalnotify

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/locale"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/webpush"
)

// DefaultPushInterval is how often each manager looks for due pushes.
const DefaultPushInterval = 5 * time.Second

// pushBatch is how many pushes one claim takes; the batch is sent in
// parallel.
const pushBatch = 16

// claimedPush is one leased push with the browser it goes to.
type claimedPush struct {
	id, org, user, browser uuid.UUID
	host                   uuid.UUID
	attempts               int
	content                mailContent
	to                     webpush.Subscription
}

// PushStore is the push dispatcher's storage (PushSQLStore).
type PushStore interface {
	Claim(ctx context.Context, lease time.Duration, limit int) ([]claimedPush, error)
	// Recipient is ErrNotFound when the membership is gone.
	Recipient(ctx context.Context, org, user uuid.UUID) (mailRecipient, error)
	Complete(ctx context.Context, p claimedPush, text string) error
	Retry(ctx context.Context, p claimedPush, in time.Duration, errText, text string) error
	End(ctx context.Context, p claimedPush, status, errText, text string) error
	FailStuck(ctx context.Context) (int64, error)
}

// PushSender sends one message to a browser and records what it did
// (browserpush.Sender): the error wraps webpush's outcome sentinels.
type PushSender interface {
	Send(ctx context.Context, browser uuid.UUID, to webpush.Subscription, m webpush.Message) error
}

// PushDispatcher sends the pushes the pass queued (4.44c R8), the mail
// dispatcher's twin: due rows are claimed under a lease, the recipient
// and the person's push cell are judged again, the notification is
// rendered in the person's language and sent; a temporary failure or an
// unreachable push service is retried on the outbox's backoff up to its
// attempts cap, a gone browser is forgotten with its rows (R9).
type PushDispatcher struct {
	store     PushStore
	prefs     MailPrefs
	sender    PushSender
	publicURL string
	log       *slog.Logger
}

// NewPushDispatcher wires the dispatcher; nil log takes the default.
func NewPushDispatcher(store PushStore, prefs MailPrefs, sender PushSender, publicURL string, log *slog.Logger) *PushDispatcher {
	if log == nil {
		log = slog.Default()
	}
	return &PushDispatcher{store: store, prefs: prefs, sender: sender, publicURL: publicURL, log: log}
}

// Run dispatches every interval (DefaultPushInterval when zero) until ctx
// ends; a panicking tick is logged and the next one runs.
func (d *PushDispatcher) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultPushInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.tickSafely(ctx)
		}
	}
}

func (d *PushDispatcher) tickSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			d.log.ErrorContext(ctx, "personal push tick panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if _, err := d.Tick(ctx); err != nil && ctx.Err() == nil {
		d.log.ErrorContext(ctx, "personal push dispatch failed", "err", err)
	}
}

// Tick ends stuck rows once, then sends every due push, one claimed batch
// at a time, until a batch comes back short.
func (d *PushDispatcher) Tick(ctx context.Context) (int, error) {
	if n, err := d.store.FailStuck(ctx); err != nil {
		d.log.ErrorContext(ctx, "fail stuck personal pushes", "err", err)
	} else if n > 0 {
		d.log.WarnContext(ctx, "ended personal pushes that exhausted the claim backstop", "count", n)
	}
	total := 0
	for {
		claimed, err := d.store.Claim(ctx, mailLease, pushBatch)
		if err != nil {
			return total, err
		}
		var wg sync.WaitGroup
		for _, p := range claimed {
			wg.Go(func() { d.deliver(ctx, p) })
		}
		wg.Wait()
		total += len(claimed)
		if len(claimed) < pushBatch || ctx.Err() != nil {
			return total, nil
		}
	}
}

// deliver sends one claimed push and records the outcome. A send the
// shutdown cut short records nothing and is left to its lease, as are
// panics.
func (d *PushDispatcher) deliver(ctx context.Context, p claimedPush) {
	defer func() {
		if r := recover(); r != nil {
			d.log.ErrorContext(ctx, "personal push panicked", "push", p.id, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	record := func(err error) {
		if err != nil {
			d.log.ErrorContext(wctx, "record a personal push", "push", p.id, "err", err)
		}
	}
	r, err := d.store.Recipient(ctx, p.org, p.user)
	switch {
	case errors.Is(err, ErrNotFound):
		record(d.store.End(wctx, p, mailSkipped, "the person is no longer a member", ""))
		return
	case err != nil:
		if ctx.Err() == nil {
			record(d.retryOrFail(wctx, p, err, ""))
		}
		return
	case !r.active || !notifyprefs.Allowed(p.content.Event, r.role, r.extras):
		record(d.store.End(wctx, p, mailSkipped, "the person may no longer see this", ""))
		return
	}
	wants, err := d.prefs.Wants(ctx, p.user, p.org, p.host, p.content.Event)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			record(d.retryOrFail(wctx, p, err, ""))
		}
		return
	case !wants:
		record(d.store.End(wctx, p, mailCancelled, "the person turned this push off", ""))
		return
	}
	n := renderPush(locale.Resolve(r.locale, r.defaultLocale), p.content, r.orgName, r.orgSlug, d.publicURL)
	text := n.Body
	sendErr := d.sender.Send(ctx, p.browser, p.to, webpush.Message{Payload: n.Payload(), TTL: pushTTL, Urgency: pushUrgency(p.content.Event)})
	if sendErr != nil && ctx.Err() != nil {
		d.log.InfoContext(wctx, "personal push interrupted by shutdown; leaving it to its lease", "push", p.id, "err", sendErr)
		return
	}
	switch {
	case sendErr == nil:
		record(d.store.Complete(wctx, p, text))
	case errors.Is(sendErr, webpush.ErrGone):
		// The browser is forgotten and this row went with it.
	case errors.Is(sendErr, webpush.ErrRejected):
		d.log.WarnContext(wctx, "personal push rejected", "push", p.id, "err", sendErr)
		record(d.store.End(wctx, p, mailFailed, mailErrorText(sendErr), text))
	default:
		d.log.WarnContext(wctx, "personal push not sent", "push", p.id, "attempt", p.attempts, "err", sendErr)
		record(d.retryOrFail(wctx, p, sendErr, text))
	}
}

// retryOrFail reschedules p on the outbox's backoff, or fails it once the
// outbox's attempts cap is reached.
func (d *PushDispatcher) retryOrFail(ctx context.Context, p claimedPush, err error, text string) error {
	if p.attempts >= notify.MaxAttempts {
		return d.store.End(ctx, p, mailFailed, mailErrorText(err), text)
	}
	return d.store.Retry(ctx, p, notify.RetryDelay(p.attempts), mailErrorText(err), text)
}
