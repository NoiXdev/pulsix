package statuspages

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// The custom domains' store (plan 5C-2): SQLStore implements DomainStore,
// and the public reads by domain for Service.

// GetDomain implements DomainStore.
func (s *SQLStore) GetDomain(ctx context.Context, orgID, pageID uuid.UUID) (Domain, error) {
	r, err := s.q.GetStatusPageDomain(ctx, gen.GetStatusPageDomainParams{OrgID: orgID, PageID: pageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("read status page domain: %w", err)
	}
	return domainFrom(r), nil
}

// UpsertDomain implements DomainStore.
func (s *SQLStore) UpsertDomain(ctx context.Context, orgID, pageID uuid.UUID, domain, token string) (Domain, error) {
	r, err := s.q.UpsertStatusPageDomain(ctx, gen.UpsertStatusPageDomainParams{OrgID: orgID, PageID: pageID, Domain: domain, Token: token})
	if db.IsForeignKeyViolation(err) {
		return Domain{}, ErrNotFound
	}
	if err != nil {
		return Domain{}, fmt.Errorf("store status page domain: %w", err)
	}
	return domainFrom(r), nil
}

// DeleteDomain implements DomainStore.
func (s *SQLStore) DeleteDomain(ctx context.Context, orgID, pageID uuid.UUID) error {
	n, err := s.q.DeleteStatusPageDomain(ctx, gen.DeleteStatusPageDomainParams{OrgID: orgID, PageID: pageID})
	return affected("delete status page domain", n, err)
}

// SaveDomainCheck implements DomainStore.
func (s *SQLStore) SaveDomainCheck(ctx context.Context, d Domain, prev *time.Time) (bool, error) {
	n, err := s.q.SaveStatusPageDomainCheck(ctx, gen.SaveStatusPageDomainCheckParams{
		VerifiedAt: db.NullTime(d.VerifiedAt), UnverifiedAt: db.NullTime(d.UnverifiedAt), CheckedAt: db.NullTime(d.CheckedAt),
		Failures: int32(min(d.Failures, 1<<30)), FailingSince: db.NullTime(d.FailingSince), LastResult: string(d.LastResult), //nolint:gosec // bounded
		OrgID: d.OrgID, PageID: d.PageID, Domain: d.Domain, Token: d.Token, PrevCheckedAt: db.NullTime(prev),
	})
	if db.IsUniqueViolation(err) {
		return false, ErrDomainInUse
	}
	if err != nil {
		return false, fmt.Errorf("save status page domain check: %w", err)
	}
	return n > 0, nil
}

// DueDomains implements DomainStore. It runs unscoped: the round checks
// every organization's claims.
func (s *SQLStore) DueDomains(ctx context.Context, due, dueError time.Time, limit int) ([]Domain, error) {
	rows, err := s.q.ListDueStatusPageDomains(ctx, gen.ListDueStatusPageDomainsParams{
		Due: pgtype.Timestamptz{Time: due, Valid: true}, DueError: pgtype.Timestamptz{Time: dueError, Valid: true}, MaxRows: int32(min(limit, 1<<20)), //nolint:gosec // bounded
	})
	if err != nil {
		return nil, fmt.Errorf("list due status page domains: %w", err)
	}
	out := make([]Domain, len(rows))
	for i, r := range rows {
		out[i] = domainFrom(r)
	}
	return out, nil
}

// DomainClaims answers every domain verified now or given up after
// lapsedAfter, with the page serving it or uuid.Nil while none does (plan
// R10; fix round 1, C1; fix round 2, N1). It runs unscoped.
func (s *SQLStore) DomainClaims(ctx context.Context, lapsedAfter time.Time) (map[string]uuid.UUID, error) {
	rows, err := s.q.ListStatusPageDomainClaims(ctx, pgtype.Timestamptz{Time: lapsedAfter, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("list status page domain claims: %w", err)
	}
	out := make(map[string]uuid.UUID, len(rows))
	for _, r := range rows {
		out[r.Domain] = r.ServingPage
	}
	return out, nil
}

// PublishedPageByDomain finds the published page pageID when it serves
// the verified domain, across organizations (plan R9; fix round 1, I1);
// ErrNotFound otherwise.
func (s *SQLStore) PublishedPageByDomain(ctx context.Context, domain string, pageID uuid.UUID) (Page, error) {
	r, err := s.q.GetPublishedStatusPageByDomain(ctx, gen.GetPublishedStatusPageByDomainParams{Domain: domain, PageID: pageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("find published status page by domain: %w", err)
	}
	return pageFrom(r.StatusPage, 0, r.LogoHash), nil
}

// PublishedLogoByDomain reads the logo of the published page pageID when
// it serves the verified domain; ErrNotFound otherwise.
func (s *SQLStore) PublishedLogoByDomain(ctx context.Context, domain string, pageID uuid.UUID) ([]byte, error) {
	png, err := s.q.GetPublishedStatusPageLogoByDomain(ctx, gen.GetPublishedStatusPageLogoByDomainParams{Domain: domain, PageID: pageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read published status page logo by domain: %w", err)
	}
	return png, nil
}

func domainFrom(r gen.StatusPageDomain) Domain {
	return Domain{
		OrgID: r.OrgID, PageID: r.PageID, Domain: r.Domain, Token: r.Token,
		VerifiedAt: db.TimePtr(r.VerifiedAt), UnverifiedAt: db.TimePtr(r.UnverifiedAt), CheckedAt: db.TimePtr(r.CheckedAt),
		Failures: int(r.Failures), FailingSince: db.TimePtr(r.FailingSince), LastResult: DomainResult(r.LastResult),
		CreatedAt: r.CreatedAt,
	}
}
