package notifyprefs

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// SQLStore implements Store on the shared *db.DB. It runs unscoped: the
// person-layer and installation rows carry no organization, so an org
// scope would hide them (plan R3); every query is keyed by the person or
// organization it was asked about.
type SQLStore struct{ q *gen.Queries }

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{q: gen.New(d)} }

// ForUser implements Store.
func (s *SQLStore) ForUser(ctx context.Context, user uuid.UUID) ([]Rule, error) {
	rows, err := s.q.ListPersonalNotifyPrefsForUser(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list notification settings of person: %w", err)
	}
	out := make([]Rule, len(rows))
	for i, r := range rows {
		out[i] = toRule(r.Layer, r.OrgID, r.UserID, r.GroupID, r.Event, r.Kind, r.Enabled)
	}
	return out, nil
}

// LoadForOrg is every rule that can decide for orgID's members, read
// through q (the notifier's transaction): installation, the organization's
// defaults, its person×org and person×group cells and its members'
// person-layer cells.
func LoadForOrg(ctx context.Context, q *gen.Queries, orgID uuid.UUID) ([]Rule, error) {
	rows, err := q.ListPersonalNotifyPrefsForOrg(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("read notification settings: %w", err)
	}
	out := make([]Rule, len(rows))
	for i, r := range rows {
		out[i] = toRule(r.Layer, r.OrgID, r.UserID, r.GroupID, r.Event, r.Kind, r.Enabled)
	}
	return out, nil
}

func toRule(layer string, org, user, group pgtype.UUID, event, kind string, enabled bool) Rule {
	return Rule{Layer: Layer(layer), OrgID: db.UUIDOrNil(org), UserID: db.UUIDOrNil(user), GroupID: db.UUIDOrNil(group),
		Cell: Cell{Event(event), Kind(kind)}, Enabled: enabled}
}

// Memberships implements Store.
func (s *SQLStore) Memberships(ctx context.Context, user uuid.UUID) ([]Membership, error) {
	rows, err := s.q.ListPersonalNotifyMemberships(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("list notification memberships: %w", err)
	}
	out := make([]Membership, len(rows))
	for i, r := range rows {
		out[i] = Membership{OrgID: r.OrgID, Slug: r.Slug, Name: r.Name, Role: tenancy.Role(r.Role), Extras: permissions(r.ExtraPermissions)}
	}
	return out, nil
}

func permissions(in []string) []tenancy.Permission {
	out := make([]tenancy.Permission, len(in))
	for i, p := range in {
		out[i] = tenancy.Permission(p)
	}
	return out
}

// Groups implements Store.
func (s *SQLStore) Groups(ctx context.Context, orgIDs []uuid.UUID) ([]Group, error) {
	rows, err := s.q.ListPersonalNotifyGroups(ctx, orgIDs)
	if err != nil {
		return nil, fmt.Errorf("list notification groups: %w", err)
	}
	out := make([]Group, len(rows))
	for i, r := range rows {
		out[i] = Group{ID: r.ID, OrgID: r.OrgID, Name: r.Name, Priority: int(r.Priority)}
	}
	return out, nil
}

// Group implements Store.
func (s *SQLStore) Group(ctx context.Context, org, id uuid.UUID) (Group, error) {
	r, err := s.q.GetPersonalNotifyGroup(ctx, gen.GetPersonalNotifyGroupParams{OrgID: org, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Group{}, ErrNotFound
	}
	if err != nil {
		return Group{}, fmt.Errorf("get notification group: %w", err)
	}
	return Group{ID: r.ID, OrgID: r.OrgID, Name: r.Name, Priority: int(r.Priority)}, nil
}

// Put implements Store.
func (s *SQLStore) Put(ctx context.Context, r Rule) error {
	err := s.q.UpsertPersonalNotifyPref(ctx, gen.UpsertPersonalNotifyPrefParams{
		Layer: string(r.Layer), OrgID: db.NullUUIDUnlessNil(r.OrgID), UserID: db.NullUUIDUnlessNil(r.UserID),
		GroupID: db.NullUUIDUnlessNil(r.GroupID), Event: string(r.Cell.Event), Kind: string(r.Cell.Kind), Enabled: r.Enabled,
	})
	if err != nil {
		return fmt.Errorf("save notification setting: %w", err)
	}
	return nil
}

// Delete implements Store.
func (s *SQLStore) Delete(ctx context.Context, layer Layer, org, user, group uuid.UUID, c Cell) error {
	err := s.q.DeletePersonalNotifyPref(ctx, gen.DeletePersonalNotifyPrefParams{
		Layer: string(layer), OrgID: db.NullUUIDUnlessNil(org), UserID: db.NullUUIDUnlessNil(user),
		GroupID: db.NullUUIDUnlessNil(group), Event: string(c.Event), Kind: string(c.Kind),
	})
	if err != nil {
		return fmt.Errorf("delete notification setting: %w", err)
	}
	return nil
}

// SeedInstallation implements Store: one statement per cell, each a no-op
// when the row exists, so several managers starting at once are safe.
func (s *SQLStore) SeedInstallation(ctx context.Context, rules []Rule) error {
	for _, r := range rules {
		if err := s.q.SeedPersonalNotifyInstallation(ctx, gen.SeedPersonalNotifyInstallationParams{
			Event: string(r.Cell.Event), Kind: string(r.Cell.Kind), Enabled: r.Enabled,
		}); err != nil {
			return fmt.Errorf("seed notification default %s/%s: %w", r.Cell.Event, r.Cell.Kind, err)
		}
	}
	return nil
}

// Defaults implements Store. It runs in the caller's scope: the
// organization's page is read bound to the organization, where row-level
// security admits that organization's rows and, through the read-only
// installation policy (migration 00157), the installation rows, which
// carry no organization. The query names the two layers itself, which is
// all that holds on the unscoped installation page.
func (s *SQLStore) Defaults(ctx context.Context, org uuid.UUID) ([]Rule, error) {
	rows, err := s.q.ListPersonalNotifyDefaults(ctx, org)
	if err != nil {
		return nil, fmt.Errorf("list notification defaults: %w", err)
	}
	out := make([]Rule, len(rows))
	for i, r := range rows {
		out[i] = toRule(r.Layer, r.OrgID, r.UserID, r.GroupID, r.Event, r.Kind, r.Enabled)
	}
	return out, nil
}
