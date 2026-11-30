// Package devicenotify tells an organization's notification channels about
// devices a rollout link enrolled that wait for approval, and that none
// waits any more once they were announced (backlog 3.137b, owner decision
// 4 of spec 2026-11-28 agent rollout link; plan R17). It follows the run
// request notifications (internal/requestnotify, 2.117): the setting has
// the same shape and rules, messages go through internal/notify's outbox.
package devicenotify

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/requestnotify"
)

// ErrInvalidInput is a setting that cannot be stored (400).
var ErrInvalidInput = errors.New("invalid device notification setting")

// Settings and Input are the run request notification's shapes: channels,
// an optional rotation and an optional delivery window.
type (
	Settings = requestnotify.Settings
	Input    = requestnotify.Input
)

// Store persists the setting (org-scoped).
type Store interface {
	GetSettings(ctx context.Context, orgID uuid.UUID) (Settings, error)
	// PutSettings replaces the setting; an unknown channel or rotation is
	// ErrInvalidInput.
	PutSettings(ctx context.Context, orgID uuid.UUID, in Input) error
}

// Service reads and changes the setting.
type Service struct{ store Store }

// NewService wires the service.
func NewService(store Store) *Service { return &Service{store: store} }

// Get returns the organization's setting.
func (s *Service) Get(ctx context.Context, orgID uuid.UUID) (Settings, error) {
	return s.store.GetSettings(ctx, orgID)
}

// Set validates and stores the setting by the run request setting's rules
// and returns it as stored.
func (s *Service) Set(ctx context.Context, orgID uuid.UUID, in Input) (Settings, error) {
	in, problem := requestnotify.Normalize(in)
	if problem != "" {
		return Settings{}, fmt.Errorf("%w: %s", ErrInvalidInput, problem)
	}
	if err := s.store.PutSettings(ctx, orgID, in); err != nil {
		return Settings{}, err
	}
	return s.store.GetSettings(ctx, orgID)
}
