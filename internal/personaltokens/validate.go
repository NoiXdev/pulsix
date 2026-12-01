package personaltokens

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// GrantError is a refusal of one grant: it names the organization, so the
// caller can word it, and wraps ErrNotMember, ErrAboveRole, ErrBlocked,
// ErrSwitchedOff or ErrInvalid.
type GrantError struct {
	OrgID uuid.UUID
	Err   error
}

func (e *GrantError) Error() string { return fmt.Sprintf("organization %s: %v", e.OrgID, e.Err) }

// Unwrap returns the reason.
func (e *GrantError) Unwrap() error { return e.Err }

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }

// checkGrant checks one grant the owner adds (was == nil) or changes: not a
// blocked grant, a known cap, a current membership at or above the cap,
// and — unless the cap is lowered — no admin's block of the user in the
// organization and the organization's switch on.
func (s *Service) checkGrant(ctx context.Context, userID uuid.UUID, g GrantInput, was *Grant) error {
	refuse := func(err error) error { return &GrantError{OrgID: g.OrgID, Err: err} }
	if was != nil && was.State == GrantBlocked {
		return refuse(ErrBlocked)
	}
	if !tenancy.Valid(g.Role) {
		return refuse(invalid("unknown role " + string(g.Role)))
	}
	member, err := s.members.MembershipOf(ctx, g.OrgID, userID)
	if errors.Is(err, tenancy.ErrNotMember) {
		return refuse(ErrNotMember)
	}
	if err != nil {
		return fmt.Errorf("read membership: %w", err)
	}
	if tenancy.Lower(member, g.Role) != g.Role {
		return refuse(ErrAboveRole)
	}
	if was != nil && tenancy.Lower(was.Role, g.Role) == g.Role {
		return nil // lowered: allowed even while the switch is off
	}
	// The block is per person and organization: an admin's revocation of
	// any grant of the user there, of any token (revoked ones included),
	// keeps every token of theirs out until an admin lifts it.
	blocked, err := s.store.OrgBlocked(ctx, userID, g.OrgID)
	if err != nil {
		return fmt.Errorf("read personal token block: %w", err)
	}
	if blocked {
		return refuse(ErrBlocked)
	}
	on, err := s.store.Allowed(ctx, g.OrgID)
	if err != nil {
		return fmt.Errorf("read personal token switch: %w", err)
	}
	if !on {
		return refuse(ErrSwitchedOff)
	}
	return nil
}

// grantWriteErr names the organization of a grant write the store refused
// because the membership ended meanwhile.
func grantWriteErr(orgID uuid.UUID, err error) error {
	if errors.Is(err, ErrNotMember) {
		return &GrantError{OrgID: orgID, Err: ErrNotMember}
	}
	return fmt.Errorf("store personal token grant: %w", err)
}

// checkName trims a token name and refuses a blank one.
func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", invalid("a name is required")
	}
	return name, nil
}

// checkGrantSet checks a grant set's shape: one to MaxGrantsPerToken
// grants, each organization once.
func checkGrantSet(set []GrantInput) error {
	if len(set) == 0 {
		return invalid("a personal token needs at least one organization")
	}
	if len(set) > MaxGrantsPerToken {
		return invalid(fmt.Sprintf("a personal token holds at most %d organizations", MaxGrantsPerToken))
	}
	seen := map[uuid.UUID]bool{}
	for _, g := range set {
		if seen[g.OrgID] {
			return &GrantError{OrgID: g.OrgID, Err: invalid("the organization is listed twice")}
		}
		seen[g.OrgID] = true
	}
	return nil
}

// checkAreas checks a token's areas the way organization tokens' are
// checked (spec rule 4): an assistant token needs at least one known,
// distinct area, each covered by top — the highest cap — or, for an area
// top does not cover, by viaExtra (backlog 2.152: a member's extra
// permission in a granted organization); an API token has none. It returns
// the areas in canonical order.
func checkAreas(kind auth.TokenKind, top tenancy.Role, areas []string, viaExtra func(tenancy.Area) (bool, error)) ([]string, error) {
	if kind != auth.TokenKindAssistant {
		if len(areas) > 0 {
			return nil, invalid("only assistant tokens have areas")
		}
		return nil, nil
	}
	if len(areas) == 0 {
		return nil, invalid("an assistant token needs at least one area")
	}
	seen := map[string]bool{}
	for _, a := range areas {
		if !tenancy.ValidArea(tenancy.Area(a)) {
			return nil, invalid(fmt.Sprintf("unknown area %q", a))
		}
		if seen[a] {
			return nil, invalid("area " + a + " is listed twice")
		}
		seen[a] = true
		if tenancy.RoleAllowsArea(top, tenancy.Area(a)) {
			continue
		}
		ok, err := viaExtra(tenancy.Area(a))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, invalid("area " + a + " needs more than the token's highest role " + string(top) + " allows")
		}
	}
	out := make([]string, 0, len(areas))
	for _, a := range tenancy.Areas() {
		if seen[string(a)] {
			out = append(out, string(a))
		}
	}
	return out, nil
}

// extrasCover answers checkAreas' viaExtra for userID's grants: an area is
// covered when, in one granted organization, the member's role plus their
// extra permissions there cover it while the grant does not cap the member
// below their role (the rule requireOrg's extrasApply applies at use).
// Only grantable permissions are looked up, and only when asked.
func (s *Service) extrasCover(ctx context.Context, userID uuid.UUID, grants []GrantInput) func(tenancy.Area) (bool, error) {
	return func(a tenancy.Area) (bool, error) {
		perms, _ := tenancy.AreaPermissions(a)
		for _, g := range grants {
			member, err := s.members.MembershipOf(ctx, g.OrgID, userID)
			if errors.Is(err, tenancy.ErrNotMember) {
				continue
			}
			if err != nil {
				return false, fmt.Errorf("read membership: %w", err)
			}
			if tenancy.Lower(member, g.Role) != member {
				continue
			}
			var extras []tenancy.Permission
			for _, p := range perms {
				if tenancy.Allows(member, p) || !tenancy.Grantable(p) {
					continue
				}
				has, err := s.members.HasExtraPermission(ctx, g.OrgID, userID, p)
				if err != nil {
					return false, fmt.Errorf("read extra permission: %w", err)
				}
				if has {
					extras = append(extras, p)
				}
			}
			if tenancy.RoleWithExtrasAllowsArea(member, extras, a) {
				return true, nil
			}
		}
		return false, nil
	}
}
