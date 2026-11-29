package tenancy

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// ExtraChange is what SetExtraPermissions did: the permissions it granted
// and revoked, and the member's set afterwards (never nil).
type ExtraChange struct {
	Granted []Permission
	Revoked []Permission
	Now     []Permission
}

// SetExtraPermissions makes perms target's whole set of extra permissions
// in orgID (backlog 3.137a). Every entry must be on the allow-list
// (ErrInvalidInput otherwise); duplicates collapse. target must be a member
// (ErrNotFound). actorRole is the caller's already-capped effective role,
// as for ChangeRole: a caller grants only a permission that role holds
// itself (ErrForbidden), while keeping or revoking an extra is always open.
func (s *Service) SetExtraPermissions(ctx context.Context, orgID uuid.UUID, actorRole Role, target uuid.UUID, perms []Permission) (ExtraChange, error) {
	want := make([]Permission, 0, len(perms))
	for _, p := range grantableExtras {
		if slices.Contains(perms, p) {
			want = append(want, p)
		}
	}
	for _, p := range perms {
		if !Grantable(p) {
			return ExtraChange{}, fmt.Errorf("%w: %q is not a permission a member can hold on top of their role", ErrInvalidInput, p)
		}
	}
	if _, err := s.store.GetMembership(ctx, orgID, target); err != nil {
		return ExtraChange{}, err
	}
	held, err := s.store.ListExtraPermissions(ctx, orgID, target)
	if err != nil {
		return ExtraChange{}, err
	}
	for _, p := range want {
		if !slices.Contains(held, p) && !Allows(actorRole, p) {
			return ExtraChange{}, fmt.Errorf("%w: only a member whose role includes %s can grant it", ErrForbidden, p)
		}
	}
	granted, revoked, err := s.store.ReplaceExtraPermissions(ctx, orgID, target, want)
	if err != nil {
		return ExtraChange{}, err
	}
	return ExtraChange{Granted: granted, Revoked: revoked, Now: want}, nil
}

// HasExtraPermission reports whether userID holds perm as an extra in
// orgID. A permission off the allow-list is never an extra, and the store
// is not asked about it.
func (s *Service) HasExtraPermission(ctx context.Context, orgID, userID uuid.UUID, perm Permission) (bool, error) {
	if !Grantable(perm) {
		return false, nil
	}
	return s.store.HasExtraPermission(ctx, orgID, userID, perm)
}

// grantableOnly drops stored extras the allow-list no longer names; they
// grant nothing and are not shown. Never nil.
func grantableOnly(perms []Permission) []Permission {
	out := make([]Permission, 0, len(perms))
	for _, p := range perms {
		if Grantable(p) {
			out = append(out, p)
		}
	}
	return out
}
