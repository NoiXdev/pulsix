package browserpush

import (
	"context"
	"crypto/subtle"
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
		return nil, nil, false, fmt.Errorf("read the key pair: %w", err)
	}
	return r.PublicKey, r.PrivateSealed, true, nil
}

// InsertKeys implements KeyStore.
func (s *SQLStore) InsertKeys(ctx context.Context, public, sealed []byte) error {
	if err := s.q.InsertPushInstallation(ctx, gen.InsertPushInstallationParams{PublicKey: public, PrivateSealed: sealed}); err != nil {
		return fmt.Errorf("insert the key pair: %w", err)
	}
	return nil
}

// ReplaceKeys implements KeyStore: in one transaction the pair is
// replaced while it is still old, and every subscription goes with it
// (fix round 1, F8). replaced is false when another manager replaced it
// first.
func (s *SQLStore) ReplaceKeys(ctx context.Context, old, public, sealed []byte) (bool, error) {
	tx, err := s.d.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := gen.New(tx)
	n, err := q.ReplacePushInstallation(ctx, gen.ReplacePushInstallationParams{PublicKey: public, PrivateSealed: sealed, OldPublicKey: old})
	if err != nil {
		return false, fmt.Errorf("replace the push keys: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if err := q.DeleteAllPushSubscriptions(ctx); err != nil {
		return false, fmt.Errorf("drop the subscriptions of the old key: %w", err)
	}
	return true, commit(ctx, tx, "replacement of the key pair")
}

// commit commits tx, naming what it was for when the commit fails.
func commit(ctx context.Context, tx pgx.Tx, what string) error {
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit the %s: %w", what, err)
	}
	return nil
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
			CreatedAt: r.CreatedAt, LastDeliveredAt: db.TimePtr(r.LastDeliveredAt),
			Unreachable: r.LastUnreachableAt.Valid && (!r.LastDeliveredAt.Valid || r.LastDeliveredAt.Time.Before(r.LastUnreachableAt.Time))}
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

// errRaced: a concurrent registration of the endpoint committed between
// the look-up and the insert.
var errRaced = errors.New("raced")

// sameKeys compares a stored subscription's keys with presented ones in
// constant time.
func sameKeys(p256dh, auth []byte, r Registration) bool {
	return subtle.ConstantTimeCompare(p256dh, r.P256dh)&subtle.ConstantTimeCompare(auth, r.Auth) == 1
}

// Register implements Store. In one transaction the endpoint's row is
// locked: none, a new row is inserted (MaxBrowsers per person); the
// caller's own with the same keys, it follows the session; another
// person's with the same keys, it is taken over — deleted with what is
// queued for it and inserted anew (plan R5); other keys, ErrKeysMismatch
// and nothing changes (fix round 1, F5). A concurrent insert of the same
// endpoint that commits first makes the insert find nothing to do; the
// transaction is then run once more and finds that row (F6).
func (s *SQLStore) Register(ctx context.Context, user, session uuid.UUID, r Registration, newID uuid.UUID) error {
	for range 2 {
		err := s.register(ctx, user, session, r, newID)
		if !errors.Is(err, errRaced) {
			return err
		}
	}
	return ErrConflict
}

func (s *SQLStore) register(ctx context.Context, user, session uuid.UUID, r Registration, newID uuid.UUID) error {
	tx, err := s.d.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := gen.New(tx)
	cur, err := q.LockPushSubscriptionByEndpoint(ctx, r.Endpoint)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("read the browser: %w", err)
	case !sameKeys(cur.P256dh, cur.Auth, r):
		return ErrKeysMismatch
	case cur.UserID == user:
		if _, err := q.RefreshPushSubscription(ctx, gen.RefreshPushSubscriptionParams{
			SessionID: session, Browser: r.Browser, System: r.System, ID: cur.ID, UserID: user,
		}); err != nil {
			return fmt.Errorf("refresh the browser: %w", err)
		}
		return commit(ctx, tx, "browser registration")
	default:
		if _, err := q.DeletePushSubscriptionByID(ctx, cur.ID); err != nil {
			return fmt.Errorf("take the browser over: %w", err)
		}
	}
	n, err := q.CountPushSubscriptions(ctx, user)
	if err != nil {
		return fmt.Errorf("count the browsers: %w", err)
	}
	if n >= MaxBrowsers {
		return ErrTooMany
	}
	ins, err := q.InsertPushSubscription(ctx, gen.InsertPushSubscriptionParams{
		ID: newID, UserID: user, SessionID: session, Endpoint: r.Endpoint, P256dh: r.P256dh, Auth: r.Auth,
		Browser: r.Browser, System: r.System,
	})
	if err != nil {
		return fmt.Errorf("store the browser: %w", err)
	}
	if ins == 0 {
		return errRaced
	}
	return commit(ctx, tx, "browser registration")
}

// Confirm implements Store: with the stored keys presented, the caller's
// row follows the session and is confirmed now, and another person's row
// for the endpoint goes (plan R6, fix round 1, F5, F7); with other keys
// nothing changes.
func (s *SQLStore) Confirm(ctx context.Context, user, session uuid.UUID, r Registration) (bool, error) {
	tx, err := s.d.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := gen.New(tx)
	cur, err := q.LockPushSubscriptionByEndpoint(ctx, r.Endpoint)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("read the browser: %w", err)
	case !sameKeys(cur.P256dh, cur.Auth, r):
		return false, nil
	case cur.UserID == user:
		if _, err := q.RefreshPushSubscription(ctx, gen.RefreshPushSubscriptionParams{SessionID: session, ID: cur.ID, UserID: user}); err != nil {
			return false, fmt.Errorf("bind the browser to the session: %w", err)
		}
		return true, commit(ctx, tx, "browser confirmation")
	}
	if _, err := q.DeletePushSubscriptionByID(ctx, cur.ID); err != nil {
		return false, fmt.Errorf("drop another person's browser: %w", err)
	}
	return false, commit(ctx, tx, "browser confirmation")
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

// Unreached implements Outcomes: the browser's own stamp, so the notice
// is its person's (fix round 1, F2).
func (s *SQLStore) Unreached(ctx context.Context, id uuid.UUID) error {
	if err := s.q.PushSubscriptionUnreached(ctx, id); err != nil {
		return fmt.Errorf("record the push service unreachable: %w", err)
	}
	return nil
}
