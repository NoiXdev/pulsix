package runrequests

import (
	"context"

	"github.com/google/uuid"
)

// DecisionNotifier hears about a decision that stands (backlog 2.117): an
// approval whose enqueue succeeded, or a rejection, so the channels that
// were told the request waits hear how it ended without waiting for the
// notifier's next scan. It reports nothing back: a notification never
// turns a decision that happened into an error.
type DecisionNotifier interface {
	Decided(ctx context.Context, orgID, id uuid.UUID)
}

// SetNotifier wires the decision notifier; nil (the default) reports to
// nobody.
func (s *Service) SetNotifier(n DecisionNotifier) { s.notifier = n }

// notifyDecided reports a decision that stands to the notifier, if any.
func (s *Service) notifyDecided(ctx context.Context, orgID, id uuid.UUID) {
	if s.notifier != nil {
		s.notifier.Decided(ctx, orgID, id)
	}
}

// Lookup returns a request as it is now, with its effective status and its
// token's name and state, without resolving its run picture: what a
// notification about it names.
func (s *Service) Lookup(ctx context.Context, orgID, id uuid.UUID) (Request, error) {
	r, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return Request{}, err
	}
	r.Status = s.effective(r)
	if err := s.withTokens(ctx, orgID, []*Request{&r}); err != nil {
		return Request{}, err
	}
	return r, nil
}
