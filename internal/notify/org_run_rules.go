package notify

import (
	"context"

	"github.com/google/uuid"
)

// OrgRunRules reads the organization's rules for every run (backlog
// 2.157).
func (s *Service) OrgRunRules(ctx context.Context, orgID uuid.UUID) ([]RuleView, error) {
	stored, err := s.d.Rules.OrgRunRules(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return splitRules(stored), nil
}

// SetOrgRunRules replaces the organization's rules for every run and
// returns them as stored. Only RunCategories are accepted; an unknown
// channel is ErrInvalidInput.
func (s *Service) SetOrgRunRules(ctx context.Context, orgID uuid.UUID, rules []Rule) ([]RuleView, error) {
	merged, err := mergeRules(RunCategories(), rules)
	if err != nil {
		return nil, err
	}
	if err := s.d.Rules.ReplaceOrgRunRules(ctx, orgID, merged); err != nil {
		return nil, err
	}
	return s.OrgRunRules(ctx, orgID)
}
