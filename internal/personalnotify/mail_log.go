package personalnotify

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/locale"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// MailLogLimit is how many mails the person's log shows.
const MailLogLimit = 50

// MailEntry is one line of the person's mail log (4.44b R9): when, what
// and whether it went. It carries no error text: an SMTP server's reply is
// the administrator's business.
type MailEntry struct {
	ID         uuid.UUID
	OrgName    string
	Event      notifyprefs.Event
	Subject    string
	Status     string
	CreatedAt  time.Time
	FinishedAt *time.Time
}

// MailLogStore is the log's storage (SQLStore): the person's memberships,
// newest mails and language, keyed by the person only (R11).
type MailLogStore interface {
	Memberships(ctx context.Context, user uuid.UUID) ([]notifyprefs.Membership, error)
	// ListMails is the person's newest mails among the allowed
	// (organization, event) pairs.
	ListMails(ctx context.Context, user uuid.UUID, allowed []orgEvent, limit int) ([]loggedMail, error)
	MailLanguage(ctx context.Context, user uuid.UUID) (string, error)
}

// orgEvent is an event the person may see in an organization.
type orgEvent struct {
	org   uuid.UUID
	event notifyprefs.Event
}

// loggedMail is a stored mail with what renders a subject for one not
// sent yet.
type loggedMail struct {
	entry   MailEntry
	content mailContent
}

// MailLog reads a person's own mail log.
type MailLog struct{ store MailLogStore }

// NewMailLog wires the log.
func NewMailLog(store MailLogStore) *MailLog { return &MailLog{store: store} }

// Recent is user's newest mails, newest first, only about the events the
// person's current role or extras allow in each organization, as the bell
// lists them (4.44a R11; fix round 1, F1). A mail not sent yet shows the
// subject it would be sent with now, in the person's language; a skipped
// mail shows none, since the person could no longer see what it was
// about.
func (l *MailLog) Recent(ctx context.Context, user uuid.UUID) ([]MailEntry, error) {
	ms, err := l.store.Memberships(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("read memberships: %w", err)
	}
	var allowed []orgEvent
	for _, m := range ms {
		for _, e := range allowedEvents(m) {
			allowed = append(allowed, orgEvent{m.OrgID, e})
		}
	}
	if len(allowed) == 0 {
		return []MailEntry{}, nil
	}
	rows, err := l.store.ListMails(ctx, user, allowed, MailLogLimit)
	if err != nil {
		return nil, fmt.Errorf("read the mail log: %w", err)
	}
	lang := ""
	out := make([]MailEntry, len(rows))
	for i, r := range rows {
		out[i] = r.entry
		if out[i].Status == mailSkipped {
			out[i].Subject = ""
			continue
		}
		if out[i].Subject != "" {
			continue
		}
		if lang == "" {
			if lang, err = l.store.MailLanguage(ctx, user); err != nil {
				return nil, fmt.Errorf("read the person's language: %w", err)
			}
		}
		out[i].Subject, _ = renderMail(lang, r.content, r.entry.OrgName, "", "")
	}
	return out, nil
}

// ListMails implements MailLogStore.
func (s *SQLStore) ListMails(ctx context.Context, user uuid.UUID, allowed []orgEvent, limit int) ([]loggedMail, error) {
	orgs, events := make([]uuid.UUID, len(allowed)), make([]string, len(allowed))
	for i, a := range allowed {
		orgs[i], events[i] = a.org, string(a.event)
	}
	rows, err := s.q.ListPersonalMails(ctx, gen.ListPersonalMailsParams{
		UserID: user, OrgIds: orgs, Events: events, Lim: int32(limit), //nolint:gosec // MailLogLimit
	})
	if err != nil {
		return nil, fmt.Errorf("list personal mails: %w", err)
	}
	out := make([]loggedMail, len(rows))
	for i, r := range rows {
		m := loggedMail{
			entry: MailEntry{ID: r.ID, OrgName: r.OrgName, Event: notifyprefs.Event(r.Event), Subject: r.MailSubject,
				Status: r.Status, CreatedAt: r.CreatedAt, FinishedAt: db.TimePtr(r.FinishedAt)},
			content: mailContent{Event: notifyprefs.Event(r.Event), Summary: r.Summary, Count: int(r.Count)},
		}
		if err := decodeSubject(r.Subject, &m.content.Subject); err != nil {
			return nil, err
		}
		out[i] = m
	}
	return out, nil
}

// MailLanguage implements MailLogStore: the person's language as /auth/me
// resolves it.
func (s *SQLStore) MailLanguage(ctx context.Context, user uuid.UUID) (string, error) {
	r, err := s.q.PersonalMailLanguage(ctx, user)
	if err != nil {
		return "", fmt.Errorf("read personal mail language: %w", err)
	}
	return locale.Resolve(r.Locale, r.DefaultLocale), nil
}
