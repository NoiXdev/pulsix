package rollout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore implements Store with sqlc queries on the shared *db.DB, so
// every statement joins a transaction bound to its context.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// InTx implements Store.
func (s *SQLStore) InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error {
	return s.d.WithWriteTx(ctx, orgID, fn)
}

// CreateLink implements Store. An unknown zone (the composite foreign key)
// is ErrInvalidInput.
func (s *SQLStore) CreateLink(ctx context.Context, l Link) (Link, error) {
	tags, err := json.Marshal(l.Tags)
	if err != nil {
		return Link{}, fmt.Errorf("encode tags: %w", err)
	}
	_, err = s.q.CreateRolloutLink(ctx, gen.CreateRolloutLinkParams{
		ID: l.ID, OrgID: l.OrgID, Name: l.Name, DisplayName: l.DisplayName, ZoneID: l.ZoneID, Tags: tags,
		NeedsApproval: l.NeedsApproval, AllowProbing: l.AllowProbing, MaxDevices: int32(l.MaxDevices), //nolint:gosec // bounded by validate
		ExpiresAt: l.ExpiresAt, CreatedBy: db.NullUUID(l.CreatedBy),
	})
	if db.IsForeignKeyViolation(err) {
		return Link{}, fmt.Errorf("%w: the zone does not exist in the organization", ErrInvalidInput)
	}
	if err != nil {
		return Link{}, fmt.Errorf("create rollout link: %w", err)
	}
	return s.GetLink(ctx, l.OrgID, l.ID)
}

// ListLinks implements Store.
func (s *SQLStore) ListLinks(ctx context.Context, orgID uuid.UUID) ([]Link, error) {
	rows, err := s.q.ListRolloutLinks(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list rollout links: %w", err)
	}
	out := make([]Link, 0, len(rows))
	for _, r := range rows {
		l, err := linkFrom(r.RolloutLink, r.ZoneName, r.Waiting)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// GetLink implements Store.
func (s *SQLStore) GetLink(ctx context.Context, orgID, id uuid.UUID) (Link, error) {
	r, err := s.q.GetRolloutLink(ctx, gen.GetRolloutLinkParams{OrgID: orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	if err != nil {
		return Link{}, fmt.Errorf("get rollout link: %w", err)
	}
	return linkFrom(r.RolloutLink, r.ZoneName, r.Waiting)
}

func linkFrom(r gen.RolloutLink, zone string, waiting int32) (Link, error) {
	var tags []Tag
	if err := json.Unmarshal(r.Tags, &tags); err != nil {
		return Link{}, fmt.Errorf("decode rollout link tags: %w", err)
	}
	if tags == nil {
		tags = []Tag{}
	}
	return Link{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, DisplayName: r.DisplayName, ZoneID: r.ZoneID, ZoneName: zone, Tags: tags,
		NeedsApproval: r.NeedsApproval, AllowProbing: r.AllowProbing, MaxDevices: int(r.MaxDevices),
		DevicesEnrolled: int(r.DevicesEnrolled), Waiting: int(waiting), ExpiresAt: r.ExpiresAt,
		RevokedAt: db.TimePtr(r.RevokedAt), CreatedBy: db.UUIDPtr(r.CreatedBy), CreatedAt: r.CreatedAt,
	}, nil
}

// RevokeLink implements Store.
func (s *SQLStore) RevokeLink(ctx context.Context, orgID, id uuid.UUID, by *uuid.UUID) (bool, error) {
	_, err := s.q.RevokeRolloutLink(ctx, gen.RevokeRolloutLinkParams{OrgID: orgID, ID: id, RevokedBy: db.NullUUID(by)})
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("revoke rollout link: %w", err)
	}
	if _, err := s.GetLink(ctx, orgID, id); err != nil {
		return false, err
	}
	return false, nil
}

// DeleteLinkLeftovers implements Store.
func (s *SQLStore) DeleteLinkLeftovers(ctx context.Context, orgID, id uuid.UUID) error {
	if _, err := s.q.DeleteRolloutLinkUnusedTokens(ctx, gen.DeleteRolloutLinkUnusedTokensParams{OrgID: orgID, LinkID: db.NullUUIDUnlessNil(id)}); err != nil {
		return fmt.Errorf("delete the link's unused tokens: %w", err)
	}
	if _, err := s.q.DeleteRolloutLinkPairings(ctx, gen.DeleteRolloutLinkPairingsParams{OrgID: orgID, LinkID: id}); err != nil {
		return fmt.Errorf("delete the link's pairing codes: %w", err)
	}
	return nil
}

// OpenLink implements Store.
func (s *SQLStore) OpenLink(ctx context.Context, id uuid.UUID, now time.Time) (OpenLink, error) {
	r, err := s.q.GetOpenRolloutLink(ctx, gen.GetOpenRolloutLinkParams{ID: id, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return OpenLink{}, ErrNotFound
	}
	if err != nil {
		return OpenLink{}, fmt.Errorf("open rollout link: %w", err)
	}
	return OpenLink{ID: r.ID, OrgID: r.OrgID, DisplayName: r.DisplayName, AllowProbing: r.AllowProbing}, nil
}

// CreatePairing implements Store.
func (s *SQLStore) CreatePairing(ctx context.Context, orgID, linkID, id uuid.UUID, hash []byte, expiresAt time.Time) error {
	return s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.q.DeleteStaleRolloutPairings(ctx, gen.DeleteStaleRolloutPairingsParams{OrgID: orgID, LinkID: linkID}); err != nil {
			return fmt.Errorf("clear stale pairing codes: %w", err)
		}
		if err := s.q.CreateRolloutPairing(ctx, gen.CreateRolloutPairingParams{ID: id, OrgID: orgID, LinkID: linkID, CodeHash: hash, ExpiresAt: expiresAt}); err != nil {
			return fmt.Errorf("create pairing code: %w", err)
		}
		return nil
	})
}

// PreviewPairing implements Store.
func (s *SQLStore) PreviewPairing(ctx context.Context, hash []byte, now time.Time) (Pairing, error) {
	r, err := s.q.PreviewRolloutPairing(ctx, gen.PreviewRolloutPairingParams{CodeHash: hash, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return Pairing{}, ErrNotFound
	}
	if err != nil {
		return Pairing{}, fmt.Errorf("preview pairing code: %w", err)
	}
	return Pairing{OrgID: r.OrgID, LinkID: r.LinkID, DisplayName: r.DisplayName, AllowProbing: r.AllowProbing, ExpiresAt: r.ExpiresAt}, nil
}

// ConsumePairing implements Store.
func (s *SQLStore) ConsumePairing(ctx context.Context, orgID uuid.UUID, hash []byte, now time.Time) (Pairing, error) {
	r, err := s.q.ConsumeRolloutPairing(ctx, gen.ConsumeRolloutPairingParams{OrgID: orgID, CodeHash: hash, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return Pairing{}, ErrNotFound
	}
	if err != nil {
		return Pairing{}, fmt.Errorf("consume pairing code: %w", err)
	}
	return Pairing{OrgID: orgID, LinkID: r.LinkID, ZoneID: r.ZoneID, DisplayName: r.DisplayName, AllowProbing: r.AllowProbing}, nil
}

// LockLink implements Store.
func (s *SQLStore) LockLink(ctx context.Context, orgID, id uuid.UUID, now time.Time) (Link, bool, error) {
	r, err := s.q.LockRolloutLink(ctx, gen.LockRolloutLinkParams{OrgID: orgID, ID: id, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, false, ErrNotFound
	}
	if err != nil {
		return Link{}, false, fmt.Errorf("lock rollout link: %w", err)
	}
	l, err := linkFrom(r.RolloutLink, "", 0)
	return l, r.Open, err
}

// ConsumeSlot implements Store.
func (s *SQLStore) ConsumeSlot(ctx context.Context, orgID, id uuid.UUID, now time.Time) (bool, error) {
	n, err := s.q.ConsumeRolloutLinkSlot(ctx, gen.ConsumeRolloutLinkSlotParams{OrgID: orgID, ID: id, Now: now})
	if err != nil {
		return false, fmt.Errorf("consume device slot: %w", err)
	}
	return n == 1, nil
}

// HostNamesWithPrefix implements Store.
func (s *SQLStore) HostNamesWithPrefix(ctx context.Context, orgID uuid.UUID, name string) ([]string, error) {
	names, err := s.q.HostNamesWithPrefix(ctx, gen.HostNamesWithPrefixParams{OrgID: orgID, Name: name})
	if err != nil {
		return nil, fmt.Errorf("list host names: %w", err)
	}
	return names, nil
}

// InsertDevice implements Store.
func (s *SQLStore) InsertDevice(ctx context.Context, orgID, hostID, linkID uuid.UUID, approved bool) error {
	if err := s.q.InsertRolloutDevice(ctx, gen.InsertRolloutDeviceParams{OrgID: orgID, HostID: hostID, LinkID: linkID, Approved: approved}); err != nil {
		return fmt.Errorf("insert device: %w", err)
	}
	return nil
}

// ListWaiting implements Store.
func (s *SQLStore) ListWaiting(ctx context.Context, orgID uuid.UUID) ([]WaitingDevice, error) {
	rows, err := s.q.ListWaitingRolloutDevices(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list waiting devices: %w", err)
	}
	out := make([]WaitingDevice, len(rows))
	for i, r := range rows {
		out[i] = WaitingDevice{HostID: r.HostID, Name: r.HostName, OS: r.Os, OSVersion: r.OsVersion, LinkID: r.LinkID, LinkName: r.LinkName, EnrolledAt: r.EnrolledAt}
	}
	return out, nil
}

// LockWaiting implements Store.
func (s *SQLStore) LockWaiting(ctx context.Context, orgID, hostID uuid.UUID) (WaitingDevice, error) {
	r, err := s.q.LockWaitingRolloutDevice(ctx, gen.LockWaitingRolloutDeviceParams{OrgID: orgID, HostID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return WaitingDevice{}, ErrNotFound
	}
	if err != nil {
		return WaitingDevice{}, fmt.Errorf("lock the waiting device: %w", err)
	}
	return WaitingDevice{HostID: r.HostID, Name: r.HostName, LinkName: r.LinkName}, nil
}

// Approve implements Store.
func (s *SQLStore) Approve(ctx context.Context, orgID, hostID uuid.UUID, by *uuid.UUID) error {
	n, err := s.q.ApproveRolloutDevice(ctx, gen.ApproveRolloutDeviceParams{OrgID: orgID, HostID: hostID, ApprovedBy: db.NullUUID(by)})
	if err != nil {
		return fmt.Errorf("approve device: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// IsWaiting reports whether hostID is a device waiting for approval
// (hosts.WaitingDevices).
func (s *SQLStore) IsWaiting(ctx context.Context, orgID, hostID uuid.UUID) (bool, error) {
	waiting, err := s.q.IsWaitingRolloutDevice(ctx, gen.IsWaitingRolloutDeviceParams{OrgID: orgID, HostID: hostID})
	if err != nil {
		return false, fmt.Errorf("read waiting device: %w", err)
	}
	return waiting, nil
}
