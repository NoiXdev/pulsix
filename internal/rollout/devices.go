package rollout

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Device is the host a link's enrolment created.
type Device struct {
	HostID   uuid.UUID
	Name     string
	LinkName string
	// Waiting reports that the device waits for approval.
	Waiting bool
}

// maxDeviceName leaves room for a -NNNN suffix within the agent
// certificate's 64 characters.
const maxDeviceName = 58

// EnrolDevice creates the device a link's enrolment token enrols (plan
// R11, R12). It runs inside the claim's transaction (ctx is bound to it):
// the link is locked, one device slot is taken, and the host is created
// as an unmanaged client with the link's tags, monitored at once unless
// the link needs approval. A link that is no longer open is ErrRefused; a
// name another claim took meanwhile is ErrNameTaken. Every failure rolls
// the claim back, so nothing is consumed.
func (s *Service) EnrolDevice(ctx context.Context, orgID, linkID uuid.UUID, presented string) (Device, error) {
	now := s.now()
	l, open, err := s.store.LockLink(ctx, orgID, linkID, now)
	if errors.Is(err, ErrNotFound) {
		return Device{}, ErrRefused
	}
	if err != nil {
		return Device{}, fmt.Errorf("lock the link: %w", err)
	}
	if !open {
		return Device{}, ErrRefused
	}
	ok, err := s.store.ConsumeSlot(ctx, orgID, linkID, now)
	if err != nil {
		return Device{}, fmt.Errorf("take a device slot: %w", err)
	}
	if !ok {
		return Device{}, ErrRefused
	}
	base := DeviceName(presented)
	taken, err := s.store.HostNamesWithPrefix(ctx, orgID, base)
	if err != nil {
		return Device{}, fmt.Errorf("read the host names: %w", err)
	}
	name := freeName(base, taken)
	hostID, err := s.hosts.CreateDeviceHost(ctx, orgID, l.ZoneID, name, l.Tags, !l.NeedsApproval)
	if err != nil {
		return Device{}, err
	}
	if err := s.store.InsertDevice(ctx, orgID, hostID, linkID, !l.NeedsApproval); err != nil {
		return Device{}, fmt.Errorf("record the device: %w", err)
	}
	return Device{HostID: hostID, Name: name, LinkName: l.Name, Waiting: l.NeedsApproval}, nil
}

// DeviceName turns the name an agent presents into a host name (plan
// R12): lower case, every run of other characters one '-', no leading or
// trailing '-' or '.', at most maxDeviceName characters; "device" when
// nothing is left.
func DeviceName(presented string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(presented) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	name := strings.Trim(b.String(), "-.")
	if len(name) > maxDeviceName {
		name = strings.TrimRight(name[:maxDeviceName], "-.")
	}
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", ".")
	}
	if name == "" {
		return "device"
	}
	return name
}

// freeName is base, or base-2, base-3, … whichever taken lacks first.
func freeName(base string, taken []string) string {
	used := make(map[string]bool, len(taken))
	for _, t := range taken {
		used[t] = true
	}
	if !used[base] {
		return base
	}
	for i := 2; ; i++ {
		if n := base + "-" + strconv.Itoa(i); !used[n] {
			return n
		}
	}
}

// WaitingDevice is a device on the waiting list.
type WaitingDevice struct {
	HostID     uuid.UUID
	Name       string
	OS         string
	OSVersion  string
	LinkID     uuid.UUID
	LinkName   string
	EnrolledAt time.Time
}

// ListWaiting is the organization's devices waiting for approval, oldest
// first.
func (s *Service) ListWaiting(ctx context.Context, orgID uuid.UUID) ([]WaitingDevice, error) {
	return s.store.ListWaiting(ctx, orgID)
}

// Approve lets a waiting device in: it is recorded as approved and its
// host's monitoring is turned on, in one transaction (plan R14). The
// monitoring flip replaces the resolve generation, so the agent's next
// heartbeat brings its checks. A host that is not a waiting device is
// ErrNotFound.
func (s *Service) Approve(ctx context.Context, orgID, hostID uuid.UUID, by *uuid.UUID) (WaitingDevice, error) {
	var d WaitingDevice
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		var err error
		if d, err = s.store.LockWaiting(ctx, orgID, hostID); err != nil {
			return err
		}
		if err := s.store.Approve(ctx, orgID, hostID, by); err != nil {
			return fmt.Errorf("approve the device: %w", err)
		}
		if err := s.hosts.SetMonitored(ctx, orgID, hostID); err != nil {
			return fmt.Errorf("monitor the device: %w", err)
		}
		return nil
	})
	return d, err
}

// Reject turns a waiting device away: its host, which the link created,
// is deleted with its agent's certificate registrations, so the agent's
// serial is refused from then on (the answer a revocation gives), and the
// waiting entry goes with it. The agent's open streams are cut once that
// committed: a cut before the commit would let the agent reconnect with
// the serial still registered. A host that is not a waiting device is
// ErrNotFound.
func (s *Service) Reject(ctx context.Context, orgID, hostID uuid.UUID) (WaitingDevice, error) {
	var d WaitingDevice
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		var err error
		if d, err = s.store.LockWaiting(ctx, orgID, hostID); err != nil {
			return err
		}
		if err := s.hosts.DeleteHost(ctx, orgID, hostID); err != nil {
			return fmt.Errorf("delete the device's host: %w", err)
		}
		return nil
	})
	if err != nil {
		return WaitingDevice{}, err
	}
	if s.streams != nil {
		s.streams.CloseHost(hostID)
	}
	return d, nil
}
