package browserpush

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/locale"
)

// SQLStore is the package's storage on the pool, unscoped: the
// subscriptions carry no organization and are reached by the person's id
// only (plan R4).
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// LoadKeys implements KeyStore.
func (s *SQLStore) LoadKeys(ctx context.Context) (public, sealed []byte, found bool, err error) {
	r, err := s.q.GetPushInstallation(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	return r.PublicKey, r.PrivateSealed, true, nil
}

// InsertKeys implements KeyStore.
func (s *SQLStore) InsertKeys(ctx context.Context, public, sealed []byte) error {
	return s.q.InsertPushInstallation(ctx, gen.InsertPushInstallationParams{PublicKey: public, PrivateSealed: sealed})
}

// Unreachable implements Store: the latest push attempt could not reach
// its push service (plan R12).
func (s *SQLStore) Unreachable(ctx context.Context) (bool, error) {
	r, err := s.q.GetPushInstallation(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the push services' reachability: %w", err)
	}
	return r.LastUnreachableAt.Valid && (!r.LastOkAt.Valid || r.LastOkAt.Time.Before(r.LastUnreachableAt.Time)), nil
}

// List implements Store.
func (s *SQLStore) List(ctx context.Context, user uuid.UUID) ([]Browser, error) {
	rows, err := s.q.ListPushSubscriptions(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list the browsers: %w", err)
	}
	out := make([]Browser, len(rows))
	for i, r := range rows {
		out[i] = Browser{ID: r.ID, Session: db.UUIDOrNil(r.SessionID), Browser: r.Browser, System: r.System,
			CreatedAt: r.CreatedAt, LastDeliveredAt: db.TimePtr(r.LastDeliveredAt)}
	}
	return out, nil
}

// Targets implements Store.
func (s *SQLStore) Targets(ctx context.Context, user uuid.UUID) ([]Target, error) {
	rows, err := s.q.ListPushTargets(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list the browsers: %w", err)
	}
	out := make([]Target, len(rows))
	for i, r := range rows {
		out[i] = Target{ID: r.ID, Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth}
	}
	return out, nil
}

// Register implements Store in one transaction: another person's row for
// the endpoint is deleted (its queued pushes go with it), then the
// caller's row is inserted or refreshed (plan R5). A person already at
// MaxBrowsers who registers a new endpoint gets ErrTooMany.
func (s *SQLStore) Register(ctx context.Context, user, session uuid.UUID, r Registration, newID uuid.UUID) error {
	tx, err := s.d.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := gen.New(tx)
	own := false
	cur, err := q.LockPushSubscriptionByEndpoint(ctx, r.Endpoint)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("read the browser: %w", err)
	case cur.UserID == user:
		own = true
	default:
		if _, err := q.DeletePushSubscriptionByID(ctx, cur.ID); err != nil {
			return fmt.Errorf("take the browser over: %w", err)
		}
	}
	if !own {
		n, err := q.CountPushSubscriptions(ctx, user)
		if err != nil {
			return fmt.Errorf("count the browsers: %w", err)
		}
		if n >= MaxBrowsers {
			return ErrTooMany
		}
	}
	if err := q.UpsertPushSubscription(ctx, gen.UpsertPushSubscriptionParams{
		ID: newID, UserID: user, SessionID: session, Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth,
		Browser: r.Browser, System: r.System,
	}); err != nil {
		return fmt.Errorf("store the browser: %w", err)
	}
	return tx.Commit(ctx)
}

// Confirm implements Store: the caller's row follows the session; another
// person's row for the endpoint goes (plan R6).
func (s *SQLStore) Confirm(ctx context.Context, user, session uuid.UUID, endpoint string) (bool, error) {
	if _, err := s.q.DeleteForeignPushSubscription(ctx, gen.DeleteForeignPushSubscriptionParams{Endpoint: endpoint, UserID: user}); err != nil {
		return false, fmt.Errorf("drop another person's browser: %w", err)
	}
	n, err := s.q.BindPushSubscription(ctx, gen.BindPushSubscriptionParams{SessionID: session, Endpoint: endpoint, UserID: user})
	if err != nil {
		return false, fmt.Errorf("bind the browser to the session: %w", err)
	}
	return n > 0, nil
}

// Remove implements Store.
func (s *SQLStore) Remove(ctx context.Context, user, id uuid.UUID) (bool, error) {
	n, err := s.q.DeleteOwnPushSubscription(ctx, gen.DeleteOwnPushSubscriptionParams{ID: id, UserID: user})
	if err != nil {
		return false, fmt.Errorf("remove the browser: %w", err)
	}
	return n > 0, nil
}

// Language implements Store: the person's language as /auth/me resolves
// it.
func (s *SQLStore) Language(ctx context.Context, user uuid.UUID) (string, error) {
	r, err := s.q.PersonalMailLanguage(ctx, user)
	if err != nil {
		return "", fmt.Errorf("read the person's language: %w", err)
	}
	return locale.Resolve(r.Locale, r.DefaultLocale), nil
}

// Delivered implements Outcomes.
func (s *SQLStore) Delivered(ctx context.Context, id uuid.UUID) error {
	if err := s.q.PushSubscriptionDelivered(ctx, id); err != nil {
		return fmt.Errorf("record the delivery: %w", err)
	}
	if err := s.q.StampPushOK(ctx); err != nil {
		return fmt.Errorf("record the push services reachable: %w", err)
	}
	return nil
}

// Gone implements Outcomes: the browser is forgotten, and its queued
// pushes with it.
func (s *SQLStore) Gone(ctx context.Context, id uuid.UUID) error {
	if _, err := s.q.DeletePushSubscriptionByID(ctx, id); err != nil {
		return fmt.Errorf("forget the browser: %w", err)
	}
	return nil
}

// Unreached implements Outcomes.
func (s *SQLStore) Unreached(ctx context.Context) error {
	if err := s.q.StampPushUnreachable(ctx); err != nil {
		return fmt.Errorf("record the push services unreachable: %w", err)
	}
	return nil
}
