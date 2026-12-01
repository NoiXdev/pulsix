package statuspages

import (
	"context"

	"github.com/google/uuid"
)

// UpdateAppearance replaces a page's accent colour, indexing switch and
// label overrides (plan 5C-1 R6-R9, R11) and returns the page before and
// after; the general settings stay as they are.
func (s *Service) UpdateAppearance(ctx context.Context, orgID, id uuid.UUID, in Appearance) (after, before Page, err error) {
	accent, err := normalizeAccent(in.AccentColor)
	if err != nil {
		return Page{}, Page{}, err
	}
	labels, err := normalizeLabels(in.Labels)
	if err != nil {
		return Page{}, Page{}, err
	}
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, id); err != nil {
			return err
		}
		if before, err = s.store.GetPage(ctx, orgID, id); err != nil {
			return err
		}
		p := before
		p.AccentColor, p.Indexable, p.Labels = accent, in.Indexable, labels
		if err := s.store.UpdateAppearance(ctx, p); err != nil {
			return err
		}
		after, err = s.store.GetPage(ctx, orgID, id)
		return err
	})
	return after, before, err
}

// SetLogo checks and re-encodes an uploaded image (ProcessLogo) and makes
// it the page's logo, replacing any earlier one.
func (s *Service) SetLogo(ctx context.Context, orgID, id uuid.UUID, raw []byte) (Page, Logo, error) {
	logo, err := ProcessLogo(raw)
	if err != nil {
		return Page{}, Logo{}, err
	}
	var out Page
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, id); err != nil {
			return err
		}
		if err := s.store.SetLogo(ctx, orgID, id, logo); err != nil {
			return err
		}
		out, err = s.store.GetPage(ctx, orgID, id)
		return err
	})
	return out, logo, err
}

// RemoveLogo removes the page's logo; ErrNotFound when it has none.
func (s *Service) RemoveLogo(ctx context.Context, orgID, id uuid.UUID) (Page, error) {
	var out Page
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.LockPage(ctx, orgID, id); err != nil {
			return err
		}
		if err := s.store.DeleteLogo(ctx, orgID, id); err != nil {
			return err
		}
		var err error
		out, err = s.store.GetPage(ctx, orgID, id)
		return err
	})
	return out, err
}

// Logo reads the page's logo for the editor; ErrNotFound when the page or
// its logo does not exist.
func (s *Service) Logo(ctx context.Context, orgID, id uuid.UUID) (Logo, error) {
	return s.store.GetLogo(ctx, orgID, id)
}

// PublicLogo reads the logo of the published page with slug, as the
// public listener serves it (plan 5C-1 R5). An unknown, malformed or
// unpublished slug and a page without a logo are all ErrNotFound.
func (s *Service) PublicLogo(ctx context.Context, slug string) ([]byte, error) {
	if ValidateSlug(slug) != nil {
		return nil, ErrNotFound
	}
	return s.store.PublishedLogo(ctx, slug)
}
