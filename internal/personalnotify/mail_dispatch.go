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
	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Mail dispatch tuning (4.44b R2): the outbox's lease and batch; its
// attempts cap and backoff are notify.MaxAttempts and notify.RetryDelay.
const (
	// DefaultMailInterval is how often each manager looks for due mails.
	DefaultMailInterval = 5 * time.Second
	mailBatch           = 8
	mailLease           = 2 * time.Minute
	maxMailError        = 500
)

// Mail statuses (personal_notify_mails.status).
const (
	mailSent      = "sent"
	mailFailed    = "failed"
	mailSkipped   = "skipped"
	mailCancelled = "cancelled"
)

// claimedMail is one leased mail.
type claimedMail struct {
	id, org, user uuid.UUID
	// host is the alert's host whose monitoring groups decide the cell
	// (a summary's: its first notice's); uuid.Nil for none.
	host     uuid.UUID
	attempts int
	content  mailContent
}

// mailRecipient is who a mail goes to now and what decides whether they
// may still get it.
type mailRecipient struct {
	email, defaultLocale string
	locale               *string
	active               bool
	orgName, orgSlug     string
	role                 tenancy.Role
	extras               []tenancy.Permission
}

// MailStore is the dispatcher's storage (MailSQLStore).
type MailStore interface {
	Claim(ctx context.Context, lease time.Duration, limit int) ([]claimedMail, error)
	// Recipient is ErrNotFound when the membership is gone.
	Recipient(ctx context.Context, org, user uuid.UUID) (mailRecipient, error)
	Complete(ctx context.Context, m claimedMail, subject string) error
	Retry(ctx context.Context, m claimedMail, in time.Duration, errText, subject string) error
	End(ctx context.Context, m claimedMail, status, errText, subject string) error
	FailStuck(ctx context.Context) (int64, error)
}

// MailPrefs says whether a person's e-mail cell still wants a mail
// (MailPrefsResolver): resolved again before every attempt (fix round 1,
// F2).
type MailPrefs interface {
	Wants(ctx context.Context, user, org, host uuid.UUID, event notifyprefs.Event) (bool, error)
}

// MailSender sends one mail: the invitations' mailer (mail.SMTP). Its
// error wraps mail.ErrNotConfigured when the installation has no mail
// settings.
type MailSender interface {
	Send(ctx context.Context, to, subject, body string) error
}

// MailDispatcher sends the personal mails the pass queued (4.44b R2): due
// rows are claimed under a lease, the recipient is judged again (R7), the
// mail is rendered in the person's language (R8) and sent; a failure is
// retried on the outbox's backoff up to its attempts cap. Several managers
// may run one each.
type MailDispatcher struct {
	store     MailStore
	prefs     MailPrefs
	sender    MailSender
	publicURL string
	log       *slog.Logger
}

// NewMailDispatcher wires the dispatcher; nil log takes the default.
func NewMailDispatcher(store MailStore, prefs MailPrefs, sender MailSender, publicURL string, log *slog.Logger) *MailDispatcher {
	if log == nil {
		log = slog.Default()
	}
	return &MailDispatcher{store: store, prefs: prefs, sender: sender, publicURL: publicURL, log: log}
}

// Run dispatches every interval (DefaultMailInterval when zero) until ctx
// ends; a panicking tick is logged and the next one runs.
func (d *MailDispatcher) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultMailInterval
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

func (d *MailDispatcher) tickSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			d.log.ErrorContext(ctx, "personal mail tick panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if _, err := d.Tick(ctx); err != nil && ctx.Err() == nil {
		d.log.ErrorContext(ctx, "personal mail dispatch failed", "err", err)
	}
}

// Tick ends stuck rows once, then sends every due mail, one claimed batch
// at a time (the batch in parallel), until a batch comes back short.
func (d *MailDispatcher) Tick(ctx context.Context) (int, error) {
	if n, err := d.store.FailStuck(ctx); err != nil {
		d.log.ErrorContext(ctx, "fail stuck personal mails", "err", err)
	} else if n > 0 {
		d.log.WarnContext(ctx, "ended personal mails that exhausted the claim backstop", "count", n)
	}
	total := 0
	for {
		claimed, err := d.store.Claim(ctx, mailLease, mailBatch)
		if err != nil {
			return total, err
		}
		var wg sync.WaitGroup
		for _, m := range claimed {
			wg.Add(1)
			go func() {
				defer wg.Done()
				d.deliver(ctx, m)
			}()
		}
		wg.Wait()
		total += len(claimed)
		if len(claimed) < mailBatch || ctx.Err() != nil {
			return total, nil
		}
	}
}

// deliver sends one claimed mail and records the outcome. Like the
// outbox's, a send the shutdown cut short records nothing and is left to
// its lease, and a panic anywhere is logged and left to the lease too.
func (d *MailDispatcher) deliver(ctx context.Context, m claimedMail) {
	defer func() {
		if r := recover(); r != nil {
			d.log.ErrorContext(ctx, "personal mail panicked", "mail", m.id, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	record := func(err error) {
		if err != nil {
			d.log.ErrorContext(wctx, "record a personal mail", "mail", m.id, "err", err)
		}
	}
	r, err := d.store.Recipient(ctx, m.org, m.user)
	switch {
	case errors.Is(err, ErrNotFound):
		record(d.store.End(wctx, m, mailSkipped, "the person is no longer a member", ""))
		return
	case err != nil:
		if ctx.Err() == nil {
			record(d.retryOrFail(wctx, m, err, ""))
		}
		return
	case !r.active || !notifyprefs.Allowed(m.content.Event, r.role, r.extras):
		record(d.store.End(wctx, m, mailSkipped, "the person may no longer see this", ""))
		return
	}
	wants, err := d.prefs.Wants(ctx, m.user, m.org, m.host, m.content.Event)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			record(d.retryOrFail(wctx, m, err, ""))
		}
		return
	case !wants:
		record(d.store.End(wctx, m, mailCancelled, "the person turned this e-mail off", ""))
		return
	}
	subject, body := renderMail(locale.Resolve(r.locale, r.defaultLocale), m.content, r.orgName, r.orgSlug, d.publicURL)
	sendErr := d.sender.Send(ctx, r.email, subject, body)
	if sendErr != nil && ctx.Err() != nil {
		d.log.InfoContext(wctx, "personal mail interrupted by shutdown; leaving it to its lease", "mail", m.id, "err", sendErr)
		return
	}
	switch {
	case sendErr == nil:
		record(d.store.Complete(wctx, m, subject))
	case errors.Is(sendErr, mail.ErrNotConfigured):
		record(d.store.End(wctx, m, mailFailed, mailErrorText(sendErr), subject))
	default:
		d.log.WarnContext(wctx, "personal mail not sent", "mail", m.id, "attempt", m.attempts, "err", sendErr)
		record(d.retryOrFail(wctx, m, sendErr, subject))
	}
}

// retryOrFail reschedules m on the outbox's backoff, or fails it once the
// outbox's attempts cap is reached.
func (d *MailDispatcher) retryOrFail(ctx context.Context, m claimedMail, err error, subject string) error {
	if m.attempts >= notify.MaxAttempts {
		return d.store.End(ctx, m, mailFailed, mailErrorText(err), subject)
	}
	return d.store.Retry(ctx, m, notify.RetryDelay(m.attempts), mailErrorText(err), subject)
}

func mailErrorText(err error) string {
	msg := []rune(err.Error())
	if len(msg) > maxMailError {
		msg = append(msg[:maxMailError], '…')
	}
	return string(msg)
}
