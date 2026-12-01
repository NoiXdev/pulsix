package statussubs

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"regexp"
	"runtime/debug"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// Dispatch tuning (plan R1): the personal mail queue's lease and batch,
// the outbox's attempts cap and backoff.
const (
	// DefaultDispatchInterval is how often each manager looks for due mails.
	DefaultDispatchInterval = 5 * time.Second
	dispatchBatch           = 8
	dispatchLease           = 2 * time.Minute
	maxMailError            = 500
	// maxMailUpdates is the most updates one incident mail holds.
	maxMailUpdates = 10
)

// Mail kinds and statuses (status_page_mails).
const (
	KindConfirm     = "confirm"
	KindIncident    = "incident"
	KindMaintenance = "maintenance"
	mailFailed      = "failed"
	mailSkipped     = "skipped"
)

// ClaimedMail is one leased mail.
type ClaimedMail struct {
	ID, OrgID, SubscriberID uuid.UUID
	Kind                    string
	// RefID is the incident or window; uuid.Nil for a confirmation.
	RefID     uuid.UUID
	What      string
	UpdateIDs []uuid.UUID
	Attempts  int
}

// MailContext is who a mail goes to and its page, read when it is sent.
type MailContext struct {
	Email string
	Nonce []byte
	// UnsubscribeHash is the stored hash of the unsubscribe link.
	UnsubscribeHash []byte
	ConfirmedAt     *time.Time
	PageID          uuid.UUID
	PageName        string
	Slug            string
	Language        string
	Timezone        string
	Published       bool
	Enabled         bool
}

// IncidentRow is an incident as a mail reads it.
type IncidentRow struct {
	Title, Status, Impact string
	OnPage                bool
}

// DispatchStore is the dispatcher's storage; it reads across
// organizations.
type DispatchStore interface {
	Claim(ctx context.Context, lease time.Duration, limit int) ([]ClaimedMail, error)
	// MailContext is ErrNotFound when the subscriber is gone.
	MailContext(ctx context.Context, orgID, subscriberID uuid.UUID) (MailContext, error)
	// Incident is ErrNotFound when the incident is gone.
	Incident(ctx context.Context, orgID, incidentID, pageID uuid.UUID) (IncidentRow, error)
	// Rekey stores the unsubscribe link's hash under the current key.
	Rekey(ctx context.Context, orgID, subscriberID uuid.UUID, hash []byte) error
	// IncidentUpdates reads those of ids that still exist, newest first,
	// at most limit.
	IncidentUpdates(ctx context.Context, orgID, incidentID uuid.UUID, ids []uuid.UUID, limit int) ([]mailUpdate, error)
	Complete(ctx context.Context, m ClaimedMail) error
	Retry(ctx context.Context, m ClaimedMail, in time.Duration, errText string) error
	End(ctx context.Context, m ClaimedMail, status, errText string) error
	FailStuck(ctx context.Context) (int64, error)
}

// Sender sends one mail with extra headers; *mail.SMTP satisfies it. Its
// error wraps mail.ErrNotConfigured when the installation has no mail
// settings.
type Sender interface {
	SendWithHeaders(ctx context.Context, to, subject, body string, headers []mail.Header) error
}

// Dispatcher sends the subscription mails (plan R1, R13). Several
// managers may run one each: the claim is FOR UPDATE SKIP LOCKED plus a
// lease.
type Dispatcher struct {
	store  DispatchStore
	ann    Announcements
	sender Sender
	keys   Keys
	addr   statuspages.Addresses
	log    *slog.Logger
}

// NewDispatcher wires the dispatcher; nil log is the default.
func NewDispatcher(store DispatchStore, ann Announcements, sender Sender, keys Keys, addr statuspages.Addresses, log *slog.Logger) *Dispatcher {
	if log == nil {
		log = slog.Default()
	}
	return &Dispatcher{store: store, ann: ann, sender: sender, keys: keys, addr: addr, log: log}
}

// Run dispatches every interval (DefaultDispatchInterval when zero) until
// ctx ends; a panicking tick is logged and the next one runs.
func (d *Dispatcher) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultDispatchInterval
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

func (d *Dispatcher) tickSafely(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			d.log.ErrorContext(ctx, "status subscription mail tick panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if _, err := d.Tick(ctx); err != nil && ctx.Err() == nil {
		d.log.ErrorContext(ctx, "status subscription mail dispatch", "err", err)
	}
}

// Tick ends stuck rows once, then sends every due mail, one claimed batch
// at a time (the batch in parallel), until a batch comes back short.
func (d *Dispatcher) Tick(ctx context.Context) (int, error) {
	if n, err := d.store.FailStuck(ctx); err != nil {
		d.log.ErrorContext(ctx, "fail stuck status subscription mails", "err", err)
	} else if n > 0 {
		d.log.WarnContext(ctx, "ended status subscription mails that exhausted the claim backstop", "count", n)
	}
	total := 0
	for {
		claimed, err := d.store.Claim(ctx, dispatchLease, dispatchBatch)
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
		if len(claimed) < dispatchBatch || ctx.Err() != nil {
			return total, nil
		}
	}
}

// errSkip is a mail with nothing left to send; its text says why.
type errSkip struct{ why string }

func (e errSkip) Error() string { return e.why }

// deliver sends one claimed mail and records the outcome. Like the
// personal mail queue's, a send the shutdown cut short records nothing and
// is left to its lease, and a panic is logged and left to the lease too.
// Neither a log line nor the recorded error ever holds the address.
func (d *Dispatcher) deliver(ctx context.Context, m ClaimedMail) {
	defer func() {
		if r := recover(); r != nil {
			d.log.ErrorContext(ctx, "status subscription mail panicked", "mail", m.ID, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	record := func(err error) {
		if err != nil {
			d.log.ErrorContext(wctx, "record a status subscription mail", "mail", m.ID, "err", err)
		}
	}
	mc, err := d.store.MailContext(ctx, m.OrgID, m.SubscriberID)
	if errors.Is(err, ErrNotFound) {
		record(d.store.End(wctx, m, mailSkipped, "the subscriber is gone"))
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			record(d.retryOrFail(wctx, m, err.Error()))
		}
		return
	}
	subject, body, headers, err := d.compose(ctx, m, mc)
	var skip errSkip
	switch {
	case errors.As(err, &skip):
		record(d.store.End(wctx, m, mailSkipped, skip.why))
		return
	case err != nil:
		if ctx.Err() == nil {
			record(d.retryOrFail(wctx, m, err.Error()))
		}
		return
	}
	sendErr := d.sender.SendWithHeaders(ctx, mc.Email, subject, body, headers)
	if sendErr != nil && ctx.Err() != nil {
		d.log.InfoContext(wctx, "status subscription mail interrupted by shutdown; leaving it to its lease", "mail", m.ID)
		return
	}
	errText := ""
	if sendErr != nil {
		errText = scrub(sendErr.Error(), mc.Email)
	}
	switch {
	case sendErr == nil:
		record(d.store.Complete(wctx, m))
	case errors.Is(sendErr, mail.ErrNotConfigured):
		record(d.store.End(wctx, m, mailFailed, errText))
	default:
		d.log.WarnContext(wctx, "status subscription mail not sent", "mail", m.ID, "attempt", m.Attempts, "err", errText)
		record(d.retryOrFail(wctx, m, errText))
	}
}

// compose renders m from what is public now (plan R13); errSkip when
// nothing is left to send.
func (d *Dispatcher) compose(ctx context.Context, m ClaimedMail, mc MailContext) (subject, body string, headers []mail.Header, err error) {
	if !mc.Published || !mc.Enabled {
		return "", "", nil, errSkip{"the page no longer offers subscriptions"}
	}
	pageURL := d.addr.URL(mc.Slug)
	if pageURL == "" {
		return "", "", nil, errSkip{"status pages have no public address"}
	}
	loc, lerr := time.LoadLocation(mc.Timezone)
	if lerr != nil {
		loc = time.UTC
	}
	p := mailPage{Name: mc.PageName, URL: pageURL, Language: mc.Language, Location: loc}
	if m.Kind == KindConfirm {
		if mc.ConfirmedAt != nil {
			return "", "", nil, errSkip{"the address is confirmed already"}
		}
		subject, body = renderConfirm(p, pageURL+"/confirm?t="+d.keys.ConfirmToken(m.SubscriberID, mc.Nonce))
		return subject, body, nil, nil
	}
	if mc.ConfirmedAt == nil {
		return "", "", nil, errSkip{"the address is not confirmed"}
	}
	token := d.keys.UnsubscribeToken(m.SubscriberID)
	if hash, _ := HashToken(token); subtle.ConstantTimeCompare(hash, mc.UnsubscribeHash) != 1 {
		// The key changed since the subscriber confirmed: the stored hash
		// follows, so this mail's link works (plan R2).
		if err := d.store.Rekey(ctx, m.OrgID, m.SubscriberID, hash); err != nil {
			return "", "", nil, err
		}
	}
	unsubscribe := pageURL + "/unsubscribe?t=" + token
	headers = []mail.Header{
		{Name: "List-Unsubscribe", Value: "<" + unsubscribe + ">"},
		{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"},
	}
	switch m.Kind {
	case KindIncident:
		inc, err := d.incident(ctx, m, mc.PageID)
		if err != nil {
			return "", "", nil, err
		}
		subject, body = renderIncident(p, inc, unsubscribe)
	case KindMaintenance:
		a, err := d.announcement(ctx, m, mc.PageID)
		if err != nil {
			return "", "", nil, err
		}
		subject, body = renderMaintenance(p, m.What, a, unsubscribe)
	default:
		return "", "", nil, errSkip{"unknown kind"}
	}
	return subject, body, headers, nil
}

func (d *Dispatcher) incident(ctx context.Context, m ClaimedMail, pageID uuid.UUID) (mailIncident, error) {
	inc, err := d.store.Incident(ctx, m.OrgID, m.RefID, pageID)
	switch {
	case errors.Is(err, ErrNotFound):
		return mailIncident{}, errSkip{"the incident is gone"}
	case err != nil:
		return mailIncident{}, err
	case !inc.OnPage:
		return mailIncident{}, errSkip{"the incident is no longer on the page"}
	}
	ups, err := d.store.IncidentUpdates(ctx, m.OrgID, m.RefID, m.UpdateIDs, maxMailUpdates)
	if err != nil {
		return mailIncident{}, err
	}
	if len(ups) == 0 {
		return mailIncident{}, errSkip{"the updates are gone"}
	}
	more := max(0, len(m.UpdateIDs)-maxMailUpdates)
	return mailIncident{Title: inc.Title, Status: inc.Status, Impact: inc.Impact, Updates: ups, More: more}, nil
}

func (d *Dispatcher) announcement(ctx context.Context, m ClaimedMail, pageID uuid.UUID) (mailAnnouncement, error) {
	list, err := d.ann.Announcements(db.WithOrgScope(ctx, m.OrgID), m.OrgID, pageID)
	if err != nil {
		return mailAnnouncement{}, err
	}
	for _, a := range list {
		if a.WindowID == m.RefID {
			return mailAnnouncement{Title: a.Title, Text: a.Text, Start: a.Start, End: a.End, Active: a.Active}, nil
		}
	}
	return mailAnnouncement{}, errSkip{"the maintenance is no longer announced"}
}

// retryOrFail reschedules m on the outbox's backoff, or fails it once the
// outbox's attempts cap is reached.
func (d *Dispatcher) retryOrFail(ctx context.Context, m ClaimedMail, errText string) error {
	if r := []rune(errText); len(r) > maxMailError {
		errText = string(r[:maxMailError]) + "…"
	}
	if m.Attempts >= notify.MaxAttempts {
		return d.store.End(ctx, m, mailFailed, errText)
	}
	return d.store.Retry(ctx, m, notify.RetryDelay(m.Attempts), errText)
}

// scrub removes the address from an error text: a mail server's answer
// may quote the recipient, and the text is logged and kept.
func scrub(text, email string) string {
	if email == "" {
		return text
	}
	return regexp.MustCompile(`(?i)`+regexp.QuoteMeta(email)).ReplaceAllString(text, "[address]")
}
