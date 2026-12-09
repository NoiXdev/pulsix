package tenancy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore implements Store with sqlc queries, mirroring auth.SQLStore's
// seam: the service never imports gen or pgx directly, so it can be driven
// from the in-memory fake in service_test.go as well as the real database.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on d itself, never on its raw pool: *db.DB
// runs each statement inside the organization bound to the request context
// (db.WithOrgScope), which is what makes row-level security enforce the
// tenant boundary for memberships and invitations independently of each
// query's own WHERE clause.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// uniqueViolationCode is the PostgreSQL error code for a unique constraint
// violation (organizations.slug here).
const uniqueViolationCode = "23505"

// mapErr turns a missing row into ErrNotFound and wraps any other driver
// error with op, what the statement did.
func mapErr(op string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode
}

func (s *SQLStore) CreateOrg(ctx context.Context, o Org) error {
	_, err := s.q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: o.ID, Slug: o.Slug, Name: o.Name})
	if err != nil {
		if isUniqueViolation(err) {
			return ErrSlugTaken
		}
		return fmt.Errorf("create organization: %w", err)
	}
	return nil
}

func (s *SQLStore) GetOrgBySlug(ctx context.Context, slug string) (Org, error) {
	row, err := s.q.GetOrganizationBySlug(ctx, slug)
	if err != nil {
		return Org{}, mapErr("get organization by slug", err)
	}
	return toOrg(row), nil
}

func (s *SQLStore) GetOrgByID(ctx context.Context, id uuid.UUID) (Org, error) {
	row, err := s.q.GetOrganizationByID(ctx, id)
	if err != nil {
		return Org{}, mapErr("get organization by id", err)
	}
	return toOrg(row), nil
}

func (s *SQLStore) UpdateOrg(ctx context.Context, o Org) error {
	_, err := s.q.UpdateOrganization(ctx, gen.UpdateOrganizationParams{ID: o.ID, Name: o.Name})
	if err != nil {
		return mapErr("update organization", err)
	}
	return nil
}

func toOrg(r gen.Organization) Org {
	return Org{ID: r.ID, Slug: r.Slug, Name: r.Name, CreatedAt: r.CreatedAt}
}

func (s *SQLStore) ListOrgsForUser(ctx context.Context, userID uuid.UUID) ([]OrgMembership, error) {
	rows, err := s.q.ListMembershipsForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list memberships of user: %w", err)
	}
	out := make([]OrgMembership, len(rows))
	for i, r := range rows {
		out[i] = OrgMembership{OrgID: r.OrgID, Slug: r.Slug, Name: r.Name, Role: Role(r.Role), CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// ListAllOrgs runs outside WithOrgScope on purpose: org_memberships lets a
// query with no org scope read every row (00002_rls.sql), which is what
// counting the members of organizations the caller is not in needs.
func (s *SQLStore) ListAllOrgs(ctx context.Context, actor uuid.UUID) ([]OrgOverview, error) {
	rows, err := s.q.ListOrganizationOverviews(ctx, actor)
	if err != nil {
		return nil, fmt.Errorf("list organization overviews: %w", err)
	}
	out := make([]OrgOverview, len(rows))
	for i, r := range rows {
		out[i] = OrgOverview{ID: r.ID, Slug: r.Slug, Name: r.Name, MemberCount: int(r.MemberCount), CreatedAt: r.CreatedAt, ActorIsMember: r.ActorIsMember}
	}
	return out, nil
}

func (s *SQLStore) GetMembership(ctx context.Context, orgID, userID uuid.UUID) (Role, error) {
	row, err := s.q.GetMembership(ctx, gen.GetMembershipParams{OrgID: orgID, UserID: userID})
	if err != nil {
		return "", mapErr("get membership", err)
	}
	return Role(row.Role), nil
}

func (s *SQLStore) AddMembership(ctx context.Context, orgID, userID uuid.UUID, role Role) error {
	if err := s.q.AddMembership(ctx, gen.AddMembershipParams{OrgID: orgID, UserID: userID, Role: gen.OrgRole(role)}); err != nil {
		return fmt.Errorf("add membership: %w", err)
	}
	return nil
}

// UpdateMembershipRole returns ErrNotFound when no row was affected — either
// because no matching membership existed, or because the query's own
// atomic last-owner guard refused the change (see tenancy_users.sql). The
// service (ChangeRole) is the one that knows which of those two it is,
// since it already looked the target's current membership up before
// calling this; the store itself makes no attempt to tell them apart.
//
// In the same transaction it drops the member's extra permissions that role
// already holds (backlog 3.137a, ruling R13), so a later demotion cannot
// bring one back to life, and returns the ones it dropped; extras the new
// role lacks are kept.
func (s *SQLStore) UpdateMembershipRole(ctx context.Context, orgID, userID uuid.UUID, role Role) (dropped []Permission, err error) {
	err = s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		n, err := s.q.UpdateMembershipRole(ctx, gen.UpdateMembershipRoleParams{OrgID: orgID, UserID: userID, Role: gen.OrgRole(role)})
		if err != nil {
			return fmt.Errorf("update membership role: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		held := extrasHeldBy(role)
		if len(held) == 0 {
			return nil
		}
		names := make([]string, len(held))
		for i, p := range held {
			names[i] = string(p)
		}
		gone, err := s.q.DeleteMemberPermissions(ctx, gen.DeleteMemberPermissionsParams{OrgID: orgID, UserID: userID, Permissions: names})
		if err != nil {
			return fmt.Errorf("drop extras the role holds: %w", err)
		}
		if len(gone) > 0 {
			dropped = toPermissions(gone)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return dropped, nil
}

// DeleteMembership returns ErrNotFound when no matching row existed, so a
// caller can never mistake "nothing happened" for success — the same
// guarantee SQLTokenStore.Revoke gives. As with UpdateMembershipRole above,
// this also covers the query's own atomic last-owner guard refusing the
// delete (see tenancy_users.sql); RemoveMember is what tells the two apart.
func (s *SQLStore) DeleteMembership(ctx context.Context, orgID, userID uuid.UUID) error {
	n, err := s.q.DeleteMembership(ctx, gen.DeleteMembershipParams{OrgID: orgID, UserID: userID})
	if err != nil {
		return fmt.Errorf("delete membership: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) CountOwners(ctx context.Context, orgID uuid.UUID) (int, error) {
	n, err := s.q.CountOwners(ctx, orgID)
	if err != nil {
		return 0, fmt.Errorf("count owners: %w", err)
	}
	return int(n), nil
}

func (s *SQLStore) ListMembers(ctx context.Context, orgID uuid.UUID) ([]Member, error) {
	rows, err := s.q.ListMembers(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	out := make([]Member, len(rows))
	for i, r := range rows {
		out[i] = Member{
			UserID: r.UserID, Email: r.Email, DisplayName: r.DisplayName, Role: Role(r.Role),
			DisabledAt: fromPgTimestamptz(r.DisabledAt), CreatedAt: r.CreatedAt,
			ExtraPermissions: toPermissions(r.ExtraPermissions),
		}
	}
	return out, nil
}

func (s *SQLStore) GetUserByEmail(ctx context.Context, email string) (User, error) {
	row, err := s.q.GetUserByEmail(ctx, email)
	if err != nil {
		return User{}, mapErr("get user by email", err)
	}
	return User{ID: row.ID, Email: row.Email, DisplayName: row.DisplayName, PasswordHash: row.PasswordHash}, nil
}

func (s *SQLStore) CreateUser(ctx context.Context, u User) error {
	_, err := s.q.CreateUser(ctx, gen.CreateUserParams{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName, PasswordHash: u.PasswordHash})
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func (s *SQLStore) SetUserPasswordAndName(ctx context.Context, id uuid.UUID, hash, name string) error {
	if err := s.q.SetUserPasswordAndName(ctx, gen.SetUserPasswordAndNameParams{ID: id, PasswordHash: &hash, DisplayName: name}); err != nil {
		return fmt.Errorf("set user password and name: %w", err)
	}
	return nil
}

// DisableUser returns ErrNotFound for an unknown id and ErrLastInstanceAdmin
// when the query's own atomic guard refused to disable the last active
// instance administrator (see tenancy_users.sql). The guard is what decides;
// when no row came back, the follow-up lookup only tells its outcomes
// apart: an unknown id, an account that was already disabled (left as it
// is, and so not active before), or the guard's refusal.
func (s *SQLStore) DisableUser(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	wasActive, err := s.q.DisableUser(ctx, gen.DisableUserParams{ID: id, DisabledAt: pgtype.Timestamptz{Time: at, Valid: true}})
	if err == nil {
		return wasActive, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("disable user: %w", err)
	}
	u, err := s.q.GetUserByID(ctx, id)
	if err != nil {
		return false, mapErr("get user by id", err)
	}
	if u.DisabledAt.Valid {
		return false, nil
	}
	return false, ErrLastInstanceAdmin
}

func (s *SQLStore) RevokeSessionsForUser(ctx context.Context, id uuid.UUID) error {
	if err := s.q.RevokeSessionsForUser(ctx, id); err != nil {
		return fmt.Errorf("revoke sessions of user: %w", err)
	}
	return nil
}

// RevokeTokensForUser revokes the user's organization tokens and their
// personal tokens (backlog 3.100). The two statements need no shared
// transaction: the lookups already refuse a deactivated user's tokens, so
// revoking is the second line, and a failure is returned either way.
func (s *SQLStore) RevokeTokensForUser(ctx context.Context, id uuid.UUID) error {
	if err := s.q.RevokeTokensForUser(ctx, id); err != nil {
		return fmt.Errorf("revoke organization tokens: %w", err)
	}
	if err := s.q.RevokePersonalTokensForUser(ctx, id); err != nil {
		return fmt.Errorf("revoke personal tokens: %w", err)
	}
	return nil
}

func (s *SQLStore) InsertInvite(ctx context.Context, inv Invite, tokenHash []byte) error {
	err := s.q.InsertInvite(ctx, gen.InsertInviteParams{
		ID: inv.ID, OrgID: inv.OrgID, Email: inv.Email, Role: gen.OrgRole(inv.Role),
		TokenHash: tokenHash, InvitedBy: inv.InvitedBy, ExpiresAt: inv.ExpiresAt,
	})
	if err != nil {
		return fmt.Errorf("insert invite: %w", err)
	}
	return nil
}

func (s *SQLStore) DeleteInvite(ctx context.Context, orgID, id uuid.UUID) error {
	if err := s.q.DeleteInvite(ctx, gen.DeleteInviteParams{ID: id, OrgID: orgID}); err != nil {
		return fmt.Errorf("delete invite: %w", err)
	}
	return nil
}

func (s *SQLStore) PeekInvite(ctx context.Context, tokenHash []byte, now time.Time) (Invite, error) {
	row, err := s.q.PeekInvite(ctx, gen.PeekInviteParams{TokenHash: tokenHash, Now: now, IssuerRoles: inviteIssuerRoles()})
	if err != nil {
		return Invite{}, mapErr("peek invite", err)
	}
	return Invite{
		ID: row.ID, OrgID: row.OrgID, Email: row.Email, Role: Role(row.Role),
		InvitedBy: row.InvitedBy, ExpiresAt: row.ExpiresAt,
	}, nil
}

func (s *SQLStore) TakeInvite(ctx context.Context, tokenHash []byte, now time.Time) (Invite, error) {
	row, err := s.q.TakeInvite(ctx, gen.TakeInviteParams{TokenHash: tokenHash, Now: now, IssuerRoles: inviteIssuerRoles()})
	if err != nil {
		return Invite{}, mapErr("take invite", err)
	}
	return Invite{
		ID: row.ID, OrgID: row.OrgID, Email: row.Email, Role: Role(row.Role),
		InvitedBy: row.InvitedBy, ExpiresAt: row.ExpiresAt,
	}, nil
}

func (s *SQLStore) ListPendingInvites(ctx context.Context, orgID uuid.UUID, expiresAfter time.Time) ([]PendingInvite, error) {
	rows, err := s.q.ListPendingInvites(ctx, gen.ListPendingInvitesParams{
		OrgID: orgID, ExpiresAfter: expiresAfter, IssuerRoles: inviteIssuerRoles(),
	})
	if err != nil {
		return nil, fmt.Errorf("list pending invites: %w", err)
	}
	out := make([]PendingInvite, len(rows))
	for i, r := range rows {
		out[i] = PendingInvite{
			ID: r.ID, Email: r.Email, Role: Role(r.Role), InvitedBy: r.InvitedBy,
			InvitedByName: r.InvitedByName, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt,
		}
	}
	return out, nil
}

func (s *SQLStore) RevokeInvite(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := s.q.RevokeInvite(ctx, gen.RevokeInviteParams{ID: id, OrgID: orgID})
	if err != nil {
		return fmt.Errorf("revoke invite: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) RotateInvite(ctx context.Context, orgID, id uuid.UUID, next InviteRotation) (Invite, InviteRotation, error) {
	row, err := s.q.RotateInvite(ctx, gen.RotateInviteParams{
		ID: id, OrgID: orgID, TokenHash: next.TokenHash, ExpiresAt: next.ExpiresAt, InvitedBy: next.InvitedBy,
	})
	if err != nil {
		return Invite{}, InviteRotation{}, mapErr("rotate invite", err)
	}
	inv := Invite{
		ID: row.ID, OrgID: row.OrgID, Email: row.Email, Role: Role(row.Role),
		InvitedBy: row.InvitedBy, ExpiresAt: row.ExpiresAt,
	}
	return inv, InviteRotation{TokenHash: row.PrevTokenHash, ExpiresAt: row.PrevExpiresAt, InvitedBy: row.PrevInvitedBy}, nil
}

func (s *SQLStore) RestoreInvite(ctx context.Context, orgID, id uuid.UUID, current []byte, prev InviteRotation) error {
	err := s.q.RestoreInvite(ctx, gen.RestoreInviteParams{
		ID: id, OrgID: orgID, CurrentTokenHash: current,
		PrevTokenHash: prev.TokenHash, PrevExpiresAt: prev.ExpiresAt, PrevInvitedBy: prev.InvitedBy,
	})
	if err != nil {
		return fmt.Errorf("restore invite: %w", err)
	}
	return nil
}

// inviteIssuerRoles are the roles an invitation's issuer must still hold
// for it to be accepted (backlog 7.29): those that may manage members,
// read from the permission matrix rather than repeated in SQL.
func inviteIssuerRoles() []string {
	var out []string
	for role := range rank {
		if Allows(role, PermMembersManage) {
			out = append(out, string(role))
		}
	}
	return out
}

func fromPgTimestamptz(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}
