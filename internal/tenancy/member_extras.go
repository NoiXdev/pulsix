package tenancy

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// ExtraChange is what an update of a member's extra permissions did: the
// permissions it granted and revoked, and the member's stored set
// afterwards (never nil from SetExtraPermissions).
type ExtraChange struct {
	Granted []Permission
	Revoked []Permission
	Now     []Permission
}

// SetExtraPermissions makes perms target's whole set of extra permissions
// in orgID (backlog 3.137a). Every entry must be on the allow-list
// (ErrInvalidInput otherwise); duplicates collapse. target must be a member
// (ErrNotFound). An extra the member's role already holds is refused
// (ErrExtraInRole, ruling R13), checked against the role locked with the
// write. actorRole is the caller's already-capped effective role,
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
	ch, err := s.store.UpdateExtraPermissions(ctx, orgID, target, func(role Role, held []Permission) ([]Permission, error) {
		for _, p := range want {
			if Allows(role, p) {
				return nil, fmt.Errorf("%s is %w (%s)", p, ErrExtraInRole, role)
			}
		}
		for _, p := range want {
			if !slices.Contains(held, p) && !Allows(actorRole, p) {
				return nil, fmt.Errorf("%w: only a member whose role includes %s can grant it", ErrForbidden, p)
			}
		}
		return want, nil
	})
	if err != nil {
		return ExtraChange{}, err
	}
	ch.Now = grantableOnly(ch.Now)
	return ch, nil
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

// extrasHeldBy returns the grantable permissions role already holds: the
// extras a change to role drops (ruling R13).
func extrasHeldBy(role Role) []Permission {
	var out []Permission
	for _, p := range grantableExtras {
		if Allows(role, p) {
			out = append(out, p)
		}
	}
	return out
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
