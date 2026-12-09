package screenlock

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore is the sqlc-backed Store.
type SQLStore struct {
	q   *gen.Queries
	now func() time.Time
}

// NewSQLStore builds the store. now is the manager's clock: a session's
// expiry is written from it (auth.Sessions), so whether a session is still
// live is checked against it, never against the database's now() (backlog
// 2.163). Pass time.Now in production.
func NewSQLStore(q *gen.Queries, now func() time.Time) *SQLStore {
	return &SQLStore{q: q, now: now}
}

func (s *SQLStore) PINState(ctx context.Context, userID uuid.UUID) (string, *int, bool, error) {
	row, err := s.q.GetLockPIN(ctx, userID)
	if err != nil {
		return "", nil, false, fmt.Errorf("get lock PIN: %w", err)
	}
	hash := ""
	if row.LockPinHash != nil {
		hash = *row.LockPinHash
	}
	var digits *int
	if row.LockPinDigits != nil {
		n := int(*row.LockPinDigits)
		digits = &n
	}
	return hash, digits, row.LockPinPromptedAt.Valid, nil
}

func (s *SQLStore) SetPIN(ctx context.Context, userID uuid.UUID, hash string, digits int) error {
	d := int16(digits)
	if err := s.q.SetLockPIN(ctx, gen.SetLockPINParams{UserID: userID, LockPinHash: &hash, LockPinDigits: &d}); err != nil {
		return fmt.Errorf("set lock PIN: %w", err)
	}
	return nil
}

func (s *SQLStore) RemovePIN(ctx context.Context, userID uuid.UUID) error {
	if err := s.q.RemoveLockPIN(ctx, userID); err != nil {
		return fmt.Errorf("remove lock PIN: %w", err)
	}
	return nil
}

func (s *SQLStore) MarkPrompted(ctx context.Context, userID uuid.UUID) error {
	if err := s.q.MarkLockPINPrompted(ctx, userID); err != nil {
		return fmt.Errorf("mark lock PIN prompted: %w", err)
	}
	return nil
}

func (s *SQLStore) LockSession(ctx context.Context, sessionID uuid.UUID) (bool, error) {
	n, err := s.q.LockSession(ctx, gen.LockSessionParams{ID: sessionID, Now: s.now()})
	if err != nil {
		return false, fmt.Errorf("lock session: %w", err)
	}
	return n > 0, nil
}

func (s *SQLStore) ClaimAttempt(ctx context.Context, sessionID uuid.UUID) (int, bool, error) {
	n, err := s.q.ClaimUnlockAttempt(ctx, gen.ClaimUnlockAttemptParams{ID: sessionID, Now: s.now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("claim unlock attempt: %w", err)
	}
	return int(n), true, nil
}

func (s *SQLStore) UnlockSession(ctx context.Context, sessionID uuid.UUID) error {
	if _, err := s.q.UnlockSession(ctx, sessionID); err != nil {
		return fmt.Errorf("unlock session: %w", err)
	}
	return nil
}

func (s *SQLStore) SessionState(ctx context.Context, sessionID uuid.UUID) (SessionState, bool, error) {
	row, err := s.q.GetSession(ctx, gen.GetSessionParams{ID: sessionID, Now: s.now()})
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionState{}, false, nil
	}
	if err != nil {
		return SessionState{}, false, fmt.Errorf("get session state: %w", err)
	}
	return SessionState{Locked: row.LockedAt.Valid, Failures: int(row.UnlockFailures)}, true, nil
}

func (s *SQLStore) RevokeSession(ctx context.Context, sessionID uuid.UUID) error {
	if err := s.q.RevokeSession(ctx, sessionID); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}
