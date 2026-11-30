package hosts

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrAwaitingApproval refuses turning a waiting device's monitoring or
// management on, or changing its kind, by any path but the approval
// itself (backlog 3.137b, fix round 1 finding 4). The API answers 409.
var ErrAwaitingApproval = errors.New("this device waits for approval: approve it on the Agents page")

// WaitingDevices reports whether a host is a device a rollout link enrolled
// that waits for approval (internal/rollout's store, wired in
// internal/app). It runs on the caller's context, so inside the approval's
// transaction it already sees the device approved.
type WaitingDevices interface {
	IsWaiting(ctx context.Context, orgID, hostID uuid.UUID) (bool, error)
}

// SetWaitingDevices wires the waiting list after construction.
func (s *Service) SetWaitingDevices(w WaitingDevices) { s.waiting = w }

// refuseWhileWaiting is ErrAwaitingApproval for a waiting device.
func (s *Service) refuseWhileWaiting(ctx context.Context, orgID, id uuid.UUID) error {
	if s.waiting == nil {
		return nil
	}
	waiting, err := s.waiting.IsWaiting(ctx, orgID, id)
	if err != nil {
		return fmt.Errorf("check the approval of the device: %w", err)
	}
	if waiting {
		return ErrAwaitingApproval
	}
	return nil
}

// guardWaitingUpdate refuses a full update that would turn a waiting
// device's monitoring or management on or change its kind; one that keeps
// them (a rename, an address) passes. Only an update that would change one
// of them pays the two reads.
func (s *Service) guardWaitingUpdate(ctx context.Context, orgID, id uuid.UUID, in HostInput) error {
	if s.waiting == nil || (!in.Monitored && !in.Managed && in.Kind == "") {
		return nil
	}
	cur, err := s.store.GetHost(ctx, orgID, id)
	if err != nil {
		// The update itself answers for a missing host.
		return nil
	}
	if (!in.Monitored || cur.Monitored) && (!in.Managed || cur.Managed) && (in.Kind == "" || in.Kind == cur.Kind) {
		return nil
	}
	return s.refuseWhileWaiting(ctx, orgID, id)
}
