package personalnotify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// MailSQLStore is the mail dispatcher's store on the raw pool, with no
// pulsix.org_id bound: the bypass policy applies and the claim sees every
// organization, as the outbox's DeliverySQLStore does.
type MailSQLStore struct{ q *gen.Queries }

// NewMailSQLStore builds the store on d.
func NewMailSQLStore(d *db.DB) *MailSQLStore { return &MailSQLStore{q: gen.New(d.Pool())} }

// Claim implements MailStore: lease is a length; when it starts and ends
// is the database's to judge (2.80).
func (s *MailSQLStore) Claim(ctx context.Context, lease time.Duration, limit int) ([]claimedMail, error) {
	rows, err := s.q.ClaimPersonalMails(ctx, gen.ClaimPersonalMailsParams{
		Lease: pgtype.Interval{Microseconds: lease.Microseconds(), Valid: true},
		Lim:   int32(limit), //nolint:gosec // mailBatch
	})
	if err != nil {
		return nil, fmt.Errorf("claim personal mails: %w", err)
	}
	out := make([]claimedMail, len(rows))
	for i, r := range rows {
		m := claimedMail{id: r.ID, org: r.OrgID, user: r.UserID, host: db.UUIDOrNil(r.HostID), attempts: int(r.Attempts),
			content: mailContent{Event: notifyprefs.Event(r.Event), Summary: r.Summary, Count: int(r.Count), Link: r.Link}}
		if err := decodeSubject(r.Subject, &m.content.Subject); err != nil {
			return nil, err
		}
		out[i] = m
	}
	return out, nil
}

// Recipient implements MailStore; ErrNotFound when the membership is gone.
func (s *MailSQLStore) Recipient(ctx context.Context, org, user uuid.UUID) (mailRecipient, error) {
	r, err := s.q.PersonalMailRecipient(ctx, gen.PersonalMailRecipientParams{OrgID: org, UserID: user})
	if errors.Is(err, pgx.ErrNoRows) {
		return mailRecipient{}, ErrNotFound
	}
	if err != nil {
		return mailRecipient{}, fmt.Errorf("read the mail's recipient: %w", err)
	}
	extras := make([]tenancy.Permission, len(r.ExtraPermissions))
	for i, x := range r.ExtraPermissions {
		extras[i] = tenancy.Permission(x)
	}
	return mailRecipient{email: r.Email, locale: r.Locale, defaultLocale: r.DefaultLocale, active: r.Active,
		orgName: r.OrgName, orgSlug: r.OrgSlug, role: tenancy.Role(r.Role), extras: extras}, nil
}

// Complete implements MailStore.
func (s *MailSQLStore) Complete(ctx context.Context, m claimedMail, subject string) error {
	if _, err := s.q.CompletePersonalMail(ctx, gen.CompletePersonalMailParams{
		ID: m.id, Attempts: int32(m.attempts), MailSubject: subject, //nolint:gosec // attempts < 20
	}); err != nil {
		return fmt.Errorf("record a personal mail sent: %w", err)
	}
	return nil
}

// Retry implements MailStore: in is added to the database's clock.
func (s *MailSQLStore) Retry(ctx context.Context, m claimedMail, in time.Duration, errText, subject string) error {
	if _, err := s.q.RetryPersonalMail(ctx, gen.RetryPersonalMailParams{
		ID: m.id, Attempts: int32(m.attempts), MailSubject: subject, LastError: errText, //nolint:gosec // attempts < 20
		RetryIn: pgtype.Interval{Microseconds: in.Microseconds(), Valid: true},
	}); err != nil {
		return fmt.Errorf("reschedule a personal mail: %w", err)
	}
	return nil
}

// End implements MailStore.
func (s *MailSQLStore) End(ctx context.Context, m claimedMail, status, errText, subject string) error {
	if _, err := s.q.EndPersonalMail(ctx, gen.EndPersonalMailParams{
		ID: m.id, Attempts: int32(m.attempts), Status: status, LastError: errText, MailSubject: subject, //nolint:gosec // attempts < 20
	}); err != nil {
		return fmt.Errorf("end a personal mail: %w", err)
	}
	return nil
}

// FailStuck implements MailStore.
func (s *MailSQLStore) FailStuck(ctx context.Context) (int64, error) {
	n, err := s.q.FailStuckPersonalMails(ctx, "gave up: the mail was claimed repeatedly without ever recording an outcome")
	if err != nil {
		return 0, fmt.Errorf("fail stuck personal mails: %w", err)
	}
	return n, nil
}
