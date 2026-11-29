package shared

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// ConversionStore's half of SQLStore (backlog 2.149, queries in
// queries/shared_convert.sql). Every method runs on the instance
// transaction InInstanceTx binds to ctx: *db.DB picks it up from there, so
// gen.New(s.d) joins it.

// InInstanceTx runs fn in one transaction with no organization bound.
func (s *SQLStore) InInstanceTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.d.WithInstanceTx(ctx, fn)
}

// LockOrgRepo implements ConversionStore.
func (s *SQLStore) LockOrgRepo(ctx context.Context, orgID, repoID uuid.UUID) (OrgRepo, error) {
	r, err := gen.New(s.d).LockOrgRepo(ctx, gen.LockOrgRepoParams{OrgID: orgID, ID: repoID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrgRepo{}, ErrNotFound
		}
		return OrgRepo{}, fmt.Errorf("lock repository: %w", err)
	}
	return OrgRepo{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, URL: r.Url, Branch: r.Branch, Subpath: r.Subpath,
		SharedRepoID: db.UUIDPtr(r.SharedRepoID),
	}, nil
}

// GetOrgRepo implements ConversionStore.
func (s *SQLStore) GetOrgRepo(ctx context.Context, orgID, repoID uuid.UUID) (OrgRepo, error) {
	r, err := gen.New(s.d).GetOrgRepo(ctx, gen.GetOrgRepoParams{OrgID: orgID, ID: repoID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrgRepo{}, ErrNotFound
		}
		return OrgRepo{}, fmt.Errorf("get repository: %w", err)
	}
	return OrgRepo{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, URL: r.Url, Branch: r.Branch, Subpath: r.Subpath,
		SharedRepoID: db.UUIDPtr(r.SharedRepoID),
	}, nil
}

// ListReposExcept implements ConversionStore.
func (s *SQLStore) ListReposExcept(ctx context.Context, excludeID uuid.UUID) ([]OrgRepo, error) {
	rows, err := gen.New(s.d).ListReposExcept(ctx, excludeID)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	out := make([]OrgRepo, len(rows))
	for i, r := range rows {
		out[i] = OrgRepo{ID: r.ID, OrgID: r.OrgID, Name: r.Name, URL: r.Url, SharedRepoID: db.UUIDPtr(r.SharedRepoID)}
	}
	return out, nil
}

// ListOrganizationIDs implements ConversionStore.
func (s *SQLStore) ListOrganizationIDs(ctx context.Context) ([]uuid.UUID, error) {
	ids, err := gen.New(s.d).ListOrganizationIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list organizations: %w", err)
	}
	return ids, nil
}

// CreateDefinition implements ConversionStore.
func (s *SQLStore) CreateDefinition(ctx context.Context, def RepoDefinition) (RepoDefinition, error) {
	row, err := gen.New(s.d).CreateSharedRepoFrom(ctx, gen.CreateSharedRepoFromParams{
		ID: def.ID, Name: def.Name, Url: def.URL, Branch: def.Branch, Subpath: def.Subpath,
		OriginOrgID: db.NullUUID(def.OriginOrgID),
	})
	if err != nil {
		if db.IsUniqueViolation(err) {
			return RepoDefinition{}, ErrNameTaken
		}
		return RepoDefinition{}, fmt.Errorf("create shared repo: %w", err)
	}
	return toDefinition(row), nil
}

// LinkProjection implements ConversionStore.
func (s *SQLStore) LinkProjection(ctx context.Context, orgID, repoID, defID uuid.UUID) error {
	n, err := gen.New(s.d).LinkRepoToDefinition(ctx, gen.LinkRepoToDefinitionParams{OrgID: orgID, ID: repoID, SharedRepoID: defID})
	if err != nil {
		return fmt.Errorf("link repository to definition: %w", err)
	}
	if n == 0 {
		return ErrAlreadyShared
	}
	return nil
}

// ProjectIntoOrgs implements ConversionStore with InsertProjectedRepos'
// one-statement insert. A unique violation means an organization took the
// name after the check read it; the transaction is aborted at that point,
// so it is reported as the plain ErrNameTaken.
func (s *SQLStore) ProjectIntoOrgs(ctx context.Context, def RepoDefinition, orgIDs []uuid.UUID) error {
	if len(orgIDs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(orgIDs))
	for i := range orgIDs {
		ids[i] = uuid.Must(uuid.NewV7())
	}
	name, url, branch, subpath := ProjectedRepoColumns(def)
	if err := gen.New(s.d).InsertProjectedRepos(ctx, gen.InsertProjectedReposParams{
		Ids: ids, OrgIds: orgIDs, Name: name, Url: url, Branch: branch, Subpath: subpath,
		SharedRepoID: db.NullUUID(&def.ID),
	}); err != nil {
		if db.IsUniqueViolation(err) {
			return ErrNameTaken
		}
		return fmt.Errorf("insert projected repos: %w", err)
	}
	return nil
}

// LockDefinition implements ConversionStore.
func (s *SQLStore) LockDefinition(ctx context.Context, id uuid.UUID) (RepoDefinition, error) {
	row, err := gen.New(s.d).LockSharedRepo(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RepoDefinition{}, ErrNotFound
		}
		return RepoDefinition{}, fmt.Errorf("lock shared repo: %w", err)
	}
	return toDefinition(row), nil
}

// DefinitionTemplateNames implements ConversionStore.
func (s *SQLStore) DefinitionTemplateNames(ctx context.Context, id uuid.UUID) ([]string, error) {
	names, err := gen.New(s.d).SharedRepoTemplateNames(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list template definitions: %w", err)
	}
	return names, nil
}

// LockProjections implements ConversionStore with 2.90's
// ListProjectedReposForUpdate.
func (s *SQLStore) LockProjections(ctx context.Context, defID uuid.UUID) error {
	if _, err := gen.New(s.d).ListProjectedReposForUpdate(ctx, defID); err != nil {
		return fmt.Errorf("lock projections: %w", err)
	}
	return nil
}

// ProjectionUsage implements ConversionStore.
func (s *SQLStore) ProjectionUsage(ctx context.Context, defID uuid.UUID) ([]ProjectionUsage, error) {
	rows, err := gen.New(s.d).ProjectionUsage(ctx, defID)
	if err != nil {
		return nil, fmt.Errorf("read projection usage: %w", err)
	}
	out := make([]ProjectionUsage, len(rows))
	for i, r := range rows {
		out[i] = ProjectionUsage{
			RepoID: r.ID, OrgID: r.OrgID, Configured: r.Configured, Playbook: r.HasPlaybook,
			Template: r.HasTemplate, Schedule: r.HasSchedule, Run: r.HasRun, Trigger: r.HasTrigger,
		}
	}
	return out, nil
}

// DeleteProjection implements ConversionStore. The usage check ran on
// locked rows first; a foreign-key violation here is the backstop for a
// referencing table that check does not know.
func (s *SQLStore) DeleteProjection(ctx context.Context, orgID, defID uuid.UUID) error {
	if _, err := gen.New(s.d).DeleteProjectedRepo(ctx, gen.DeleteProjectedRepoParams{OrgID: orgID, SharedRepoID: defID}); err != nil {
		if db.IsForeignKeyViolation(err) {
			return &InUseError{OrgID: orgID}
		}
		return fmt.Errorf("delete projected repo: %w", err)
	}
	return nil
}

// UnlinkProjection implements ConversionStore.
func (s *SQLStore) UnlinkProjection(ctx context.Context, orgID, defID uuid.UUID) (uuid.UUID, error) {
	id, err := gen.New(s.d).UnlinkRepoFromDefinition(ctx, gen.UnlinkRepoFromDefinitionParams{OrgID: orgID, SharedRepoID: defID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, ErrNotFound
		}
		return uuid.Nil, fmt.Errorf("unlink projection: %w", err)
	}
	return id, nil
}

// DeleteDefinition implements ConversionStore.
func (s *SQLStore) DeleteDefinition(ctx context.Context, id uuid.UUID) error {
	n, err := gen.New(s.d).DeleteSharedRepo(ctx, id)
	if err != nil {
		return fmt.Errorf("delete shared repo: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
