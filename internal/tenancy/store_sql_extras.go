package tenancy

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// foreignKeyViolationCode is the PostgreSQL error code for a foreign key
// violation: here, an extra permission for someone who is not a member.
const foreignKeyViolationCode = "23503"

// ReplaceExtraPermissions makes perms userID's whole set of extra
// permissions in orgID, in one statement, and reports what it granted and
// revoked. ErrNotFound when userID is not a member of orgID.
//
// Test fixtures only; production writes go through UpdateExtraPermissions
// (row lock, allow-list, R7, R13), which calls it inside its locked
// transaction once Service.SetExtraPermissions' checks passed.
func (s *SQLStore) ReplaceExtraPermissions(ctx context.Context, orgID, userID uuid.UUID, perms []Permission) (granted, revoked []Permission, err error) {
	names := make([]string, len(perms))
	for i, p := range perms {
		names[i] = string(p)
	}
	rows, err := s.q.ReplaceMemberPermissions(ctx, gen.ReplaceMemberPermissionsParams{OrgID: orgID, UserID: userID, Permissions: names})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolationCode {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("replace extra permissions: %w", err)
	}
	for _, r := range rows {
		if r.Change == "granted" {
			granted = append(granted, Permission(r.Permission))
		} else {
			revoked = append(revoked, Permission(r.Permission))
		}
	}
	return granted, revoked, nil
}

// UpdateExtraPermissions implements Store.UpdateExtraPermissions in one
// write transaction that locks the membership row first.
func (s *SQLStore) UpdateExtraPermissions(ctx context.Context, orgID, userID uuid.UUID, decide func(role Role, held []Permission) ([]Permission, error)) (ExtraChange, error) {
	var ch ExtraChange
	err := s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		role, err := s.q.LockMembershipRole(ctx, gen.LockMembershipRoleParams{OrgID: orgID, UserID: userID})
		if err != nil {
			return mapErr("lock membership role", err)
		}
		held, err := s.ListExtraPermissions(ctx, orgID, userID)
		if err != nil {
			return err
		}
		want, err := decide(Role(role), held)
		if err != nil {
			return err
		}
		if ch.Granted, ch.Revoked, err = s.ReplaceExtraPermissions(ctx, orgID, userID, want); err != nil {
			return err
		}
		ch.Now, err = s.ListExtraPermissions(ctx, orgID, userID)
		return err
	})
	if err != nil {
		return ExtraChange{}, err
	}
	return ch, nil
}

// ListExtraPermissions returns userID's extra permissions in orgID, in name
// order.
func (s *SQLStore) ListExtraPermissions(ctx context.Context, orgID, userID uuid.UUID) ([]Permission, error) {
	names, err := s.q.ListMemberPermissions(ctx, gen.ListMemberPermissionsParams{OrgID: orgID, UserID: userID})
	if err != nil {
		return nil, fmt.Errorf("list extra permissions: %w", err)
	}
	return toPermissions(names), nil
}

// HasExtraPermission reports whether userID holds perm as an extra in orgID.
func (s *SQLStore) HasExtraPermission(ctx context.Context, orgID, userID uuid.UUID, perm Permission) (bool, error) {
	has, err := s.q.HasMemberPermission(ctx, gen.HasMemberPermissionParams{OrgID: orgID, UserID: userID, Permission: string(perm)})
	if err != nil {
		return false, fmt.Errorf("has extra permission: %w", err)
	}
	return has, nil
}

// toPermissions converts stored names, never nil.
func toPermissions(names []string) []Permission {
	out := make([]Permission, len(names))
	for i, n := range names {
		out[i] = Permission(n)
	}
	return out
}
