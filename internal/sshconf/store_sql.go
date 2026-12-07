package sshconf

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/hosts"
)

// SQLStore implements Store on *db.DB. The composite foreign keys in
// migration 00014 make a reference into another organization fail as a
// foreign key violation, reported here as ErrInvalidInput; the service
// normally rejects it earlier with a clearer message.
type SQLStore struct {
	db *db.DB
	q  *gen.Queries
}

// NewSQLStore builds the store.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{db: d, q: gen.New(d)} }

// LockHost implements Store.
func (s *SQLStore) LockHost(ctx context.Context, orgID, hostID uuid.UUID) error {
	if _, err := s.q.LockHostForSSH(ctx, gen.LockHostForSSHParams{OrgID: orgID, ID: hostID}); err != nil {
		return mapErr("lock host", err)
	}
	return nil
}

// ZoneBastionForUpdate implements Store.
func (s *SQLStore) ZoneBastionForUpdate(ctx context.Context, orgID, zoneID uuid.UUID) (*uuid.UUID, error) {
	id, err := s.q.GetZoneBastionForUpdate(ctx, gen.GetZoneBastionForUpdateParams{OrgID: orgID, ID: zoneID})
	if err != nil {
		return nil, mapErr("lock zone jump host", err)
	}
	return db.UUIDPtr(id), nil
}

// InTx implements Store: db.WithWriteTx.
func (s *SQLStore) InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error {
	return s.db.WithWriteTx(ctx, orgID, fn)
}

// chainLockKeyPrefix namespaces this lock's key within hashtext's output
// space, the same way inventory.treeLockKeyPrefix does for the sibling
// group-tree lock (see its doc comment): without a distinct prefix,
// hashtext(orgID.String()) alone would hash this lock and the group-tree
// lock to the same key for the same organization, incorrectly serializing
// two unrelated locks against each other — bastions and groups are
// separate graphs and never need to block each other.
const chainLockKeyPrefix = "bastion-chain:"

// WithChainLock runs fn against a Store bound to one transaction that holds
// orgID's jump-host chain advisory lock for the whole call (backlog 2.15):
// a chain read inside fn followed by a write inside the same fn call is
// atomic against any concurrent WithChainLock call for the same
// organization, which is what turns two racing chain edits that would
// jointly form a cycle (or a too-long chain) into one that succeeds and one
// that is rejected against the first's already-committed state.
func (s *SQLStore) WithChainLock(ctx context.Context, orgID uuid.UUID, fn func(Store) error) error {
	return s.db.WithOrg(ctx, orgID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, chainLockKeyPrefix+orgID.String()); err != nil {
			return fmt.Errorf("acquire bastion chain lock: %w", err)
		}
		return fn(&SQLStore{db: s.db, q: gen.New(tx)})
	})
}

func (s *SQLStore) CreateBastion(ctx context.Context, b Bastion) (Bastion, error) {
	row, err := s.q.CreateBastion(ctx, gen.CreateBastionParams{
		ID: b.ID, OrgID: b.OrgID, Name: b.Name, Address: b.Address, Port: int32(b.Port), Username: b.Username,
		CredentialID: db.NullUUID(b.CredentialID), ViaBastionID: db.NullUUID(b.ViaBastionID),
	})
	if err != nil {
		return Bastion{}, mapWriteErr("create jump host", err)
	}
	return toBastion(row), nil
}

func (s *SQLStore) GetBastion(ctx context.Context, orgID, id uuid.UUID) (Bastion, error) {
	row, err := s.q.GetBastion(ctx, gen.GetBastionParams{OrgID: orgID, ID: id})
	if err != nil {
		return Bastion{}, mapErr("get jump host", err)
	}
	return toBastion(row), nil
}

func (s *SQLStore) ListBastions(ctx context.Context, orgID uuid.UUID) ([]Bastion, error) {
	rows, err := s.q.ListBastions(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list jump hosts: %w", err)
	}
	out := make([]Bastion, len(rows))
	for i, r := range rows {
		out[i] = toBastion(r)
	}
	return out, nil
}

func (s *SQLStore) UpdateBastion(ctx context.Context, b Bastion) (Bastion, error) {
	row, err := s.q.UpdateBastion(ctx, gen.UpdateBastionParams{
		OrgID: b.OrgID, ID: b.ID, Name: b.Name, Address: b.Address, Port: int32(b.Port), Username: b.Username,
		CredentialID: db.NullUUID(b.CredentialID), ViaBastionID: db.NullUUID(b.ViaBastionID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Bastion{}, ErrNotFound
		}
		return Bastion{}, mapWriteErr("update jump host", err)
	}
	return toBastion(row), nil
}

func (s *SQLStore) DeleteBastion(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := s.q.DeleteBastion(ctx, gen.DeleteBastionParams{OrgID: orgID, ID: id})
	if err != nil {
		if db.IsForeignKeyViolation(err) {
			return ErrInUse
		}
		return fmt.Errorf("delete jump host: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) SetZoneBastion(ctx context.Context, orgID, zoneID uuid.UUID, bastionID *uuid.UUID) error {
	n, err := s.q.SetZoneBastion(ctx, gen.SetZoneBastionParams{OrgID: orgID, ID: zoneID, BastionID: db.NullUUID(bastionID)})
	if err != nil {
		return mapWriteErr("set zone jump host", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLStore) ZoneBastions(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	rows, err := s.q.ListZoneBastions(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list zone jump hosts: %w", err)
	}
	out := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		if id := db.UUIDPtr(r.BastionID); id != nil {
			out[r.ID] = *id
		}
	}
	return out, nil
}

func (s *SQLStore) GetHostSSH(ctx context.Context, orgID, hostID uuid.UUID) (HostSSH, error) {
	row, err := s.q.GetHostSSH(ctx, gen.GetHostSSHParams{OrgID: orgID, HostID: hostID})
	if err != nil {
		return HostSSH{}, mapErr("get host SSH settings", err)
	}
	return toHostSSH(row), nil
}

// PutHostSSH bumps the host's revision (under ifRevision, when one is given)
// and upserts its SSH settings in one transaction bound to the organization.
// The bump goes first, so a stale revision or an unknown host fails before
// the settings are touched: an unknown host is ErrNotFound and a stale
// revision ErrRevisionMismatch, as hosts.BumpRevision answers them.
func (s *SQLStore) PutHostSSH(ctx context.Context, h HostSSH, ifRevision *int64) (HostSSH, error) {
	var out HostSSH
	err := s.db.WithOrg(ctx, h.OrgID, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		rev, err := hosts.BumpRevision(ctx, q, h.OrgID, h.HostID, ifRevision)
		switch {
		case errors.Is(err, hosts.ErrNotFound):
			return ErrNotFound
		case errors.Is(err, hosts.ErrRevisionMismatch):
			return ErrRevisionMismatch
		case err != nil:
			return err
		}
		row, err := q.UpsertHostSSH(ctx, gen.UpsertHostSSHParams{
			HostID: h.HostID, OrgID: h.OrgID, Username: h.Username, Port: int32(h.Port),
			CredentialID: db.NullUUID(h.CredentialID), BastionMode: string(h.BastionMode), BastionID: db.NullUUID(h.BastionID),
		})
		if err != nil {
			return mapWriteErr("save host SSH settings", err)
		}
		out = toHostSSH(row)
		out.HostRevision = rev
		return nil
	})
	if err != nil {
		return HostSSH{}, err
	}
	return out, nil
}

func (s *SQLStore) ListHostSSH(ctx context.Context, orgID uuid.UUID) ([]HostSSH, error) {
	rows, err := s.q.ListHostSSH(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list host SSH settings: %w", err)
	}
	out := make([]HostSSH, len(rows))
	for i, r := range rows {
		out[i] = toHostSSH(r)
	}
	return out, nil
}

// mapErr answers a missing row as ErrNotFound and wraps any other
// failure with op.
func mapErr(op string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

// mapWriteErr answers a taken name as ErrNameTaken and a broken reference
// as ErrInvalidInput, and wraps any other failure with op.
func mapWriteErr(op string, err error) error {
	switch {
	case db.IsUniqueViolation(err):
		return ErrNameTaken
	case db.IsForeignKeyViolation(err):
		return ErrInvalidInput
	default:
		return fmt.Errorf("%s: %w", op, err)
	}
}

func toBastion(r gen.Bastion) Bastion {
	return Bastion{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, Address: r.Address, Port: int(r.Port), Username: r.Username,
		CredentialID: db.UUIDPtr(r.CredentialID), ViaBastionID: db.UUIDPtr(r.ViaBastionID),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func toHostSSH(r gen.HostSsh) HostSSH {
	return HostSSH{
		HostID: r.HostID, OrgID: r.OrgID, Username: r.Username, Port: int(r.Port),
		CredentialID: db.UUIDPtr(r.CredentialID), BastionMode: BastionMode(r.BastionMode), BastionID: db.UUIDPtr(r.BastionID),
		KeyPinned: r.SshHostKey != nil && *r.SshHostKey != "",
	}
}
