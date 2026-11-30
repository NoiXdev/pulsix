package notifyprefs

import (
	"context"
	"errors"
	"fmt"
)

// ErrNotReady: the delivery kind is shown but cannot deliver right now
// (e-mail without the installation's mail settings), so a cell of it
// cannot be turned on (backlog 4.44b, R6). Off and inherit are taken.
var ErrNotReady = errors.New("delivery kind not ready")

// Readiness reports whether a delivery kind can deliver now (e-mail: the
// installation's mail settings are configured).
type Readiness interface {
	Ready(ctx context.Context) (bool, error)
}

// ReadinessFunc adapts a function to Readiness.
type ReadinessFunc func(ctx context.Context) (bool, error)

// Ready implements Readiness.
func (f ReadinessFunc) Ready(ctx context.Context) (bool, error) { return f(ctx) }

// SetReadiness wires the port that says whether k can deliver; a kind
// without one is always ready. Call it while wiring, before serving.
func (s *Service) SetReadiness(k Kind, r Readiness) {
	if s.ready == nil {
		s.ready = map[Kind]Readiness{}
	}
	s.ready[k] = r
}

// Ready reports whether k can deliver now.
func (s *Service) Ready(ctx context.Context, k Kind) (bool, error) {
	r, ok := s.ready[k]
	if !ok || r == nil {
		return true, nil
	}
	ok, err := r.Ready(ctx)
	if err != nil {
		return false, fmt.Errorf("is %s ready: %w", k, err)
	}
	return ok, nil
}

// checkReady refuses turning a cell of a kind on that cannot deliver.
func (s *Service) checkReady(ctx context.Context, c Cell, v Value) error {
	if v != ValueOn {
		return nil
	}
	ok, err := s.Ready(ctx, c.Kind)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotReady, c.Kind)
	}
	return nil
}
