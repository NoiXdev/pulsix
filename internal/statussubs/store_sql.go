package statussubs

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
)

// SQLStore is Store, RoundStore and DispatchStore on Postgres. The admin
// side runs in the caller's organization scope; the public side, the
// round and the dispatcher are called without one, so the bypass policy
// lets them read across organizations, as the custom domains' round does.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

func interval(d time.Duration) pgtype.Interval {
	return pgtype.Interval{Microseconds: d.Microseconds(), Valid: true}
}

func stamp(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// InTx implements Store.
func (s *SQLStore) InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error {
	return s.d.WithWriteTx(ctx, orgID, fn)
}

// Page implements Store.
func (s *SQLStore) Page(ctx context.Context, orgID, pageID uuid.UUID) (PageInfo, error) {
	r, err := s.q.GetStatusSubsPage(ctx, gen.GetStatusSubsPageParams{OrgID: orgID, ID: pageID})
	if err != nil {
		return PageInfo{}, fmt.Errorf("read status page: %w", notFound(err))
	}
	return PageInfo{ID: r.ID, Name: r.Name, Slug: r.Slug, Published: r.Published, Enabled: r.SubscriptionsEnabled, PrivacyURL: r.PrivacyUrl}, nil
}

// SetSettings implements Store.
func (s *SQLStore) SetSettings(ctx context.Context, orgID, pageID uuid.UUID, enabled bool, privacyURL string) error {
	n, err := s.q.SetStatusPageSubscriptions(ctx, gen.SetStatusPageSubscriptionsParams{Enabled: enabled, PrivacyUrl: privacyURL, OrgID: orgID, ID: pageID})
	if err != nil {
		return fmt.Errorf("set status page subscriptions: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Counts implements Store.
func (s *SQLStore) Counts(ctx context.Context, orgID, pageID uuid.UUID) (int, int, error) {
	r, err := s.q.CountStatusPageSubscribers(ctx, gen.CountStatusPageSubscribersParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return 0, 0, fmt.Errorf("count status page subscribers: %w", err)
	}
	return int(r.Confirmed), int(r.Pending), nil
}

// List implements Store.
func (s *SQLStore) List(ctx context.Context, orgID, pageID uuid.UUID, limit int) ([]Subscriber, error) {
	rows, err := s.q.ListStatusPageSubscribers(ctx, gen.ListStatusPageSubscribersParams{OrgID: orgID, PageID: pageID, MaxRows: int32(limit)}) //nolint:gosec // MaxListed
	if err != nil {
		return nil, fmt.Errorf("list status page subscribers: %w", err)
	}
	out := make([]Subscriber, len(rows))
	for i, r := range rows {
		out[i] = Subscriber{ID: r.ID, Email: r.Email, CreatedAt: r.CreatedAt, ConfirmedAt: db.TimePtr(r.ConfirmedAt)}
	}
	return out, nil
}

// Remove implements Store.
func (s *SQLStore) Remove(ctx context.Context, orgID, pageID, id uuid.UUID) error {
	n, err := s.q.DeleteStatusPageSubscriber(ctx, gen.DeleteStatusPageSubscriberParams{OrgID: orgID, PageID: pageID, ID: id})
	if err != nil {
		return fmt.Errorf("remove status page subscriber: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SubscribablePage implements Store.
func (s *SQLStore) SubscribablePage(ctx context.Context, t Target) (uuid.UUID, uuid.UUID, error) {
	if t.Domain != "" {
		r, err := s.q.SubscribablePageByDomain(ctx, gen.SubscribablePageByDomainParams{Domain: t.Domain, PageID: t.PageID})
		if err != nil {
			return uuid.Nil, uuid.Nil, fmt.Errorf("find status page: %w", notFound(err))
		}
		return r.OrgID, r.ID, nil
	}
	r, err := s.q.SubscribablePageBySlug(ctx, t.Slug)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("find status page: %w", notFound(err))
	}
	return r.OrgID, r.ID, nil
}

// LockSubscriber implements Store.
func (s *SQLStore) LockSubscriber(ctx context.Context, orgID, pageID uuid.UUID, email string) (SubscriberState, error) {
	r, err := s.q.LockStatusPageSubscriber(ctx, gen.LockStatusPageSubscriberParams{OrgID: orgID, PageID: pageID, Email: email})
	if err != nil {
		return SubscriberState{}, fmt.Errorf("read subscriber: %w", notFound(err))
	}
	return SubscriberState{ID: r.ID, ConfirmedAt: db.TimePtr(r.ConfirmedAt), ConfirmSentAt: r.ConfirmSentAt}, nil
}

// InsertSubscriber implements Store.
func (s *SQLStore) InsertSubscriber(ctx context.Context, n NewSubscriber) (bool, error) {
	rows, err := s.q.InsertStatusPageSubscriber(ctx, gen.InsertStatusPageSubscriberParams{
		OrgID: n.OrgID, PageID: n.PageID, ID: n.ID, Email: n.Email, Nonce: n.Nonce, ConfirmHash: n.ConfirmHash,
		UnsubscribeHash: n.UnsubscribeHash, Now: n.Now, ExpiresAt: stamp(n.Expires),
	})
	if err != nil {
		return false, fmt.Errorf("add subscriber: %w", err)
	}
	return rows == 1, nil
}

// RenewSubscriber implements Store.
func (s *SQLStore) RenewSubscriber(ctx context.Context, orgID, id uuid.UUID, nonce, confirmHash []byte, now, expires time.Time) error {
	if _, err := s.q.RenewStatusPageSubscriber(ctx, gen.RenewStatusPageSubscriberParams{
		Nonce: nonce, ConfirmHash: confirmHash, Now: now, ExpiresAt: stamp(expires), OrgID: orgID, ID: id,
	}); err != nil {
		return fmt.Errorf("renew subscriber: %w", err)
	}
	return nil
}

// QueueConfirmMail implements Store.
func (s *SQLStore) QueueConfirmMail(ctx context.Context, orgID, subscriberID, mailID uuid.UUID) error {
	if err := s.q.DropUnsentConfirmMails(ctx, gen.DropUnsentConfirmMailsParams{OrgID: orgID, SubscriberID: subscriberID}); err != nil {
		return fmt.Errorf("drop unsent confirmation mails: %w", err)
	}
	if err := s.q.InsertStatusPageConfirmMail(ctx, gen.InsertStatusPageConfirmMailParams{ID: mailID, OrgID: orgID, SubscriberID: subscriberID}); err != nil {
		return fmt.Errorf("queue confirmation mail: %w", err)
	}
	return nil
}

// FindByConfirmHash implements Store.
func (s *SQLStore) FindByConfirmHash(ctx context.Context, hash []byte) (ConfirmRow, error) {
	r, err := s.q.FindStatusSubscriberByConfirmHash(ctx, hash)
	if err != nil {
		return ConfirmRow{}, fmt.Errorf("find confirmation link: %w", notFound(err))
	}
	return ConfirmRow{ID: r.ID, Hash: r.ConfirmHash, ExpiresAt: db.TimePtr(r.ExpiresAt), PageName: r.PageName}, nil
}

// Confirm implements Store.
func (s *SQLStore) Confirm(ctx context.Context, id uuid.UUID, hash []byte, now time.Time) (bool, error) {
	n, err := s.q.ConfirmStatusPageSubscriber(ctx, gen.ConfirmStatusPageSubscriberParams{Now: stamp(now), ID: id, Hash: hash})
	if err != nil {
		return false, fmt.Errorf("confirm subscriber: %w", err)
	}
	return n == 1, nil
}

// FindByUnsubscribeHash implements Store.
func (s *SQLStore) FindByUnsubscribeHash(ctx context.Context, hash []byte) (uuid.UUID, []byte, error) {
	r, err := s.q.FindStatusSubscriberByUnsubscribeHash(ctx, hash)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("find unsubscribe link: %w", notFound(err))
	}
	return r.ID, r.UnsubscribeHash, nil
}

// DeleteSubscriber implements Store.
func (s *SQLStore) DeleteSubscriber(ctx context.Context, id uuid.UUID) error {
	if _, err := s.q.DeleteStatusSubscriberByID(ctx, id); err != nil {
		return fmt.Errorf("delete subscriber: %w", err)
	}
	return nil
}
