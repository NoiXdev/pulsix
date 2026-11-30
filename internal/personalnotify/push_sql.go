package personalnotify

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/webpush"
)

// PushSQLStore is the push dispatcher's store on the raw pool, with no
// organization bound, as MailSQLStore.
type PushSQLStore struct {
	q    *gen.Queries
	mail *MailSQLStore
}

// NewPushSQLStore builds the store on d.
func NewPushSQLStore(d *db.DB) *PushSQLStore {
	return &PushSQLStore{q: gen.New(d.Pool()), mail: NewMailSQLStore(d)}
}

// Claim implements PushStore.
func (s *PushSQLStore) Claim(ctx context.Context, lease time.Duration, limit int) ([]claimedPush, error) {
	rows, err := s.q.ClaimPersonalPushes(ctx, gen.ClaimPersonalPushesParams{
		Lease: pgtype.Interval{Microseconds: lease.Microseconds(), Valid: true},
		Lim:   int32(limit), //nolint:gosec // pushBatch
	})
	if err != nil {
		return nil, fmt.Errorf("claim personal pushes: %w", err)
	}
	out := make([]claimedPush, len(rows))
	for i, r := range rows {
		p := claimedPush{id: r.ID, org: r.OrgID, user: r.UserID, browser: r.SubscriptionID, host: db.UUIDOrNil(r.HostID), attempts: int(r.Attempts),
			content: mailContent{Event: notifyprefs.Event(r.Event), Summary: r.Summary, Count: int(r.Count), Link: r.Link},
			to:      webpush.Subscription{Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth}}
		if err := decodeSubject(r.Subject, &p.content.Subject); err != nil {
			return nil, err
		}
		out[i] = p
	}
	return out, nil
}

// Recipient implements PushStore with the mail's recipient read.
func (s *PushSQLStore) Recipient(ctx context.Context, org, user uuid.UUID) (mailRecipient, error) {
	return s.mail.Recipient(ctx, org, user)
}

// Complete implements PushStore.
func (s *PushSQLStore) Complete(ctx context.Context, p claimedPush, text string) error {
	if _, err := s.q.CompletePersonalPush(ctx, gen.CompletePersonalPushParams{
		ID: p.id, Attempts: int32(p.attempts), PushText: text, //nolint:gosec // attempts < 20
	}); err != nil {
		return fmt.Errorf("record a personal push sent: %w", err)
	}
	return nil
}

// Retry implements PushStore: in is added to the database's clock.
func (s *PushSQLStore) Retry(ctx context.Context, p claimedPush, in time.Duration, errText, text string) error {
	if _, err := s.q.RetryPersonalPush(ctx, gen.RetryPersonalPushParams{
		ID: p.id, Attempts: int32(p.attempts), PushText: text, LastError: errText, //nolint:gosec // attempts < 20
		RetryIn: pgtype.Interval{Microseconds: in.Microseconds(), Valid: true},
	}); err != nil {
		return fmt.Errorf("reschedule a personal push: %w", err)
	}
	return nil
}

// End implements PushStore.
func (s *PushSQLStore) End(ctx context.Context, p claimedPush, status, errText, text string) error {
	if _, err := s.q.EndPersonalPush(ctx, gen.EndPersonalPushParams{
		ID: p.id, Attempts: int32(p.attempts), Status: status, LastError: errText, PushText: text, //nolint:gosec // attempts < 20
	}); err != nil {
		return fmt.Errorf("end a personal push: %w", err)
	}
	return nil
}

// FailStuck implements PushStore.
func (s *PushSQLStore) FailStuck(ctx context.Context) (int64, error) {
	n, err := s.q.FailStuckPersonalPushes(ctx, "gave up: the push was claimed repeatedly without ever recording an outcome")
	if err != nil {
		return 0, fmt.Errorf("fail stuck personal pushes: %w", err)
	}
	return n, nil
}
