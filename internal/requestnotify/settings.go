// Package requestnotify tells an organization's notification channels
// about run requests that wait for a person's approval, and about their
// end (backlog 2.117, plan docs/superpowers/plans/2026-11-28-notify-
// approvers-2.117.md). It owns the organization's setting — which channels,
// optionally an on-call rotation and a delivery window — and the notifier
// that queues the messages through internal/notify's outbox. Delivery,
// retries and channel secrets stay there.
package requestnotify

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
)

// MaxChannels bounds the setting's channel list, like the weekly digest's.
const MaxChannels = 20

// ErrInvalidInput is a setting that cannot be stored; the API answers 400
// (an unknown channel or rotation included: it names an id the caller
// sent).
var ErrInvalidInput = errors.New("invalid run request notification setting")

// ChannelRef is a channel the setting names, as it is now.
type ChannelRef struct {
	ID      uuid.UUID
	Name    string
	Kind    string
	Enabled bool
}

// RotationRef is the on-call rotation the setting names.
type RotationRef struct {
	ID   uuid.UUID
	Name string
}

// Settings is an organization's run request notification setting. No
// channel and no rotation means nothing is announced; Window nil means
// messages go out at any time.
type Settings struct {
	Channels []ChannelRef
	Rotation *RotationRef
	Window   *alertroutes.Window
}

// reachesAnyone reports whether the setting names an enabled channel or a
// rotation, i.e. whether an announcement could reach anyone.
func (s Settings) reachesAnyone() bool {
	if s.Rotation != nil {
		return true
	}
	for _, c := range s.Channels {
		if c.Enabled {
			return true
		}
	}
	return false
}

// Input is what an operator submits.
type Input struct {
	Channels   []uuid.UUID
	RotationID *uuid.UUID
	Window     *alertroutes.Window
}

// Store persists the setting (org-scoped).
type Store interface {
	// GetSettings returns the setting; the zero Settings when none is
	// stored.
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

// Set validates and stores the setting and returns it as stored. Repeated
// channel ids count once; the window follows an alert route's rules.
func (s *Service) Set(ctx context.Context, orgID uuid.UUID, in Input) (Settings, error) {
	seen := make(map[uuid.UUID]bool, len(in.Channels))
	channels := make([]uuid.UUID, 0, len(in.Channels))
	for _, ch := range in.Channels {
		if ch == uuid.Nil {
			return Settings{}, fmt.Errorf("%w: a channel id is empty", ErrInvalidInput)
		}
		if !seen[ch] {
			seen[ch] = true
			channels = append(channels, ch)
		}
	}
	if len(channels) > MaxChannels {
		return Settings{}, fmt.Errorf("%w: at most %d channels", ErrInvalidInput, MaxChannels)
	}
	if in.RotationID != nil && *in.RotationID == uuid.Nil {
		return Settings{}, fmt.Errorf("%w: the rotation id is empty", ErrInvalidInput)
	}
	if in.Window != nil {
		if err := in.Window.Validate(); err != nil {
			return Settings{}, fmt.Errorf("%w: %s", ErrInvalidInput, strings.TrimPrefix(err.Error(), alertroutes.ErrInvalidInput.Error()+": "))
		}
	}
	in.Channels = channels
	if err := s.store.PutSettings(ctx, orgID, in); err != nil {
		return Settings{}, err
	}
	return s.store.GetSettings(ctx, orgID)
}
