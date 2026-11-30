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

// MailLogStore is the log's storage (SQLStore): the person's newest mails
// and their language, keyed by the person only (R11).
type MailLogStore interface {
	ListMails(ctx context.Context, user uuid.UUID, limit int) ([]loggedMail, error)
	MailLanguage(ctx context.Context, user uuid.UUID) (string, error)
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

// Recent is user's newest mails, newest first. A mail not sent yet shows
// the subject it would be sent with now, in the person's language.
func (l *MailLog) Recent(ctx context.Context, user uuid.UUID) ([]MailEntry, error) {
	rows, err := l.store.ListMails(ctx, user, MailLogLimit)
	if err != nil {
		return nil, fmt.Errorf("read the mail log: %w", err)
	}
	lang := ""
	out := make([]MailEntry, len(rows))
	for i, r := range rows {
		out[i] = r.entry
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
func (s *SQLStore) ListMails(ctx context.Context, user uuid.UUID, limit int) ([]loggedMail, error) {
	rows, err := s.q.ListPersonalMails(ctx, gen.ListPersonalMailsParams{UserID: user, Lim: int32(limit)}) //nolint:gosec // MailLogLimit
	if err != nil {
		return nil, err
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
		return "", err
	}
	return locale.Resolve(r.Locale, r.DefaultLocale), nil
}
