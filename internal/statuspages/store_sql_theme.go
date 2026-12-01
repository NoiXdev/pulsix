package statuspages

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// UpdateAppearance implements Store.
func (s *SQLStore) UpdateAppearance(ctx context.Context, p Page) error {
	labels, err := p.Labels.MarshalJSON()
	if err != nil {
		return fmt.Errorf("encode status page labels: %w", err)
	}
	n, err := s.q.UpdateStatusPageAppearance(ctx, gen.UpdateStatusPageAppearanceParams{
		OrgID: p.OrgID, ID: p.ID, AccentColor: p.AccentColor, Labels: labels, Indexable: p.Indexable,
	})
	return affected("update status page appearance", n, err)
}

// SetLogo implements Store.
func (s *SQLStore) SetLogo(ctx context.Context, orgID, pageID uuid.UUID, l Logo) error {
	err := s.q.UpsertStatusPageLogo(ctx, gen.UpsertStatusPageLogoParams{
		OrgID: orgID, PageID: pageID, Png: l.PNG, Sha256: l.SHA256,
		Width: int32(l.Width), Height: int32(l.Height), //nolint:gosec // bounded by MaxLogoSide
	})
	if db.IsForeignKeyViolation(err) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store status page logo: %w", err)
	}
	n, err := s.q.TouchStatusPage(ctx, gen.TouchStatusPageParams{OrgID: orgID, ID: pageID})
	return affected("stamp status page", n, err)
}

// DeleteLogo implements Store.
func (s *SQLStore) DeleteLogo(ctx context.Context, orgID, pageID uuid.UUID) error {
	n, err := s.q.DeleteStatusPageLogo(ctx, gen.DeleteStatusPageLogoParams{OrgID: orgID, PageID: pageID})
	if err := affected("delete status page logo", n, err); err != nil {
		return err
	}
	n, err = s.q.TouchStatusPage(ctx, gen.TouchStatusPageParams{OrgID: orgID, ID: pageID})
	return affected("stamp status page", n, err)
}

// GetLogo implements Store.
func (s *SQLStore) GetLogo(ctx context.Context, orgID, pageID uuid.UUID) (Logo, error) {
	r, err := s.q.GetStatusPageLogo(ctx, gen.GetStatusPageLogoParams{OrgID: orgID, PageID: pageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Logo{}, ErrNotFound
	}
	if err != nil {
		return Logo{}, fmt.Errorf("read status page logo: %w", err)
	}
	return Logo{PNG: r.Png, SHA256: r.Sha256, Width: int(r.Width), Height: int(r.Height)}, nil
}

// PublishedLogo implements Store. It runs unscoped, like PublishedPage.
func (s *SQLStore) PublishedLogo(ctx context.Context, slug string) ([]byte, error) {
	png, err := s.q.GetPublishedStatusPageLogo(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read published status page logo: %w", err)
	}
	return png, nil
}
