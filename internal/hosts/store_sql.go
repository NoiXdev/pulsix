package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/paging"
)

// SQLStore implements Store with sqlc queries, mirroring tenancy.SQLStore
// and audit.SQLStore's seam: the service never imports gen or pgx
// directly, so it can be driven from the in-memory fake in
// service_test.go as well as the real database.
//
// db is used directly only by QueryHosts and ReplaceManualTags
// (tags_store_sql.go): every other method goes through q, the ordinary
// sqlc-generated path, but QueryHosts' WHERE clause is built at runtime from
// a selector.Selector, which sqlc's static-query generation has no way to
// express — see QueryHosts' own doc comment — and ReplaceManualTags needs a
// transaction.
type SQLStore struct {
	q  *gen.Queries
	db *db.DB
}

// NewSQLStore builds the store on d itself, never on its raw pool: *db.DB
// runs each statement — sqlc-generated or hand-written — inside the
// organization bound to the request context (db.WithOrgScope), so row-level
// security confines zones, hosts and host tags to that organization
// independently of each query's own WHERE clause.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{q: gen.New(d), db: d} }

// uniqueViolationCode is the PostgreSQL error code for a unique constraint
// violation — zones' (org_id, slug) and hosts' (org_id, name), here.
const uniqueViolationCode = "23505"

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode
}

// mapErr answers a missing row as ErrNotFound and wraps any other
// failure with op.
func mapErr(op string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

func (s *SQLStore) CreateZone(ctx context.Context, z Zone) error {
	_, err := s.q.CreateZone(ctx, gen.CreateZoneParams{ID: z.ID, OrgID: z.OrgID, Slug: z.Slug, Name: z.Name})
	if err != nil {
		if isUniqueViolation(err) {
			return ErrNameTaken
		}
		return fmt.Errorf("create zone: %w", err)
	}
	return nil
}

func (s *SQLStore) ListZones(ctx context.Context, orgID uuid.UUID) ([]Zone, error) {
	rows, err := s.q.ListZonesForOrg(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list zones: %w", err)
	}
	out := make([]Zone, len(rows))
	for i, r := range rows {
		out[i] = toZone(r)
	}
	return out, nil
}

func (s *SQLStore) GetZone(ctx context.Context, orgID, zoneID uuid.UUID) (Zone, error) {
	row, err := s.q.GetZone(ctx, gen.GetZoneParams{ID: zoneID, OrgID: orgID})
	if err != nil {
		return Zone{}, mapErr("get zone", err)
	}
	return toZone(row), nil
}

func toZone(r gen.Zone) Zone {
	return Zone{ID: r.ID, OrgID: r.OrgID, Slug: r.Slug, Name: r.Name, BastionID: db.UUIDPtr(r.BastionID)}
}

// CreateHost inserts h with no jump host and no tags: CreateHostWith
// without extras.
func (s *SQLStore) CreateHost(ctx context.Context, h Host) error {
	_, err := s.CreateHostWith(ctx, h, HostExtras{})
	return err
}

func (s *SQLStore) GetHost(ctx context.Context, orgID, hostID uuid.UUID) (Host, error) {
	row, err := s.q.GetHost(ctx, gen.GetHostParams{ID: hostID, OrgID: orgID})
	if err != nil {
		return Host{}, mapErr("get host", err)
	}
	return fromHostRow(row)
}

// UpdateHost updates h's row and leaves its jump host and tags:
// UpdateHostWith without extras.
func (s *SQLStore) UpdateHost(ctx context.Context, h Host) (Host, error) {
	return s.UpdateHostWith(ctx, h, HostExtras{})
}

// PatchCapabilities applies a partial capabilities update in one atomic
// statement — see PatchHostCapabilities's own comment (internal/db/queries/
// hosts.sql) for why this must not be a read-modify-write.
func (s *SQLStore) PatchCapabilities(ctx context.Context, orgID, hostID uuid.UUID, managed, monitored *bool) (Host, error) {
	row, err := s.q.PatchHostCapabilities(ctx, gen.PatchHostCapabilitiesParams{
		ID: hostID, OrgID: orgID, Managed: managed, Monitored: monitored,
	})
	if err != nil {
		return Host{}, mapErr("patch host capabilities", err)
	}
	return fromHostRow(row)
}

func (s *SQLStore) DeleteHost(ctx context.Context, orgID, hostID uuid.UUID) error {
	n, err := s.q.DeleteHost(ctx, gen.DeleteHostParams{ID: hostID, OrgID: orgID})
	if err != nil {
		return fmt.Errorf("delete host: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// OrgsWithoutDefaultZone lists every organization with no zone named
// DefaultZoneSlug — see OrgsWithoutDefaultZone's own comment (internal/db/
// queries/hosts.sql) and Service.ReconcileDefaultZones for how this is
// used.
func (s *SQLStore) OrgsWithoutDefaultZone(ctx context.Context) ([]uuid.UUID, error) {
	ids, err := s.q.OrgsWithoutDefaultZone(ctx, DefaultZoneSlug)
	if err != nil {
		return nil, fmt.Errorf("list organizations without a default zone: %w", err)
	}
	return ids, nil
}

// ListHosts decodes cursor, runs the query for one extra row beyond limit
// (the standard way to learn "is there a next page" without a second COUNT
// query — see audit.SQLStore.List/page for the same technique), and
// re-encodes the cursor for the row after the last one returned.
func (s *SQLStore) ListHosts(ctx context.Context, orgID uuid.UUID, f ListFilter, cursor string, limit int) ([]Host, string, error) {
	cursorName, cursorID, err := DecodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	rows, err := s.q.ListHosts(ctx, gen.ListHostsParams{
		OrgID: orgID, ZoneID: uuidPtrToPg(f.ZoneID), Managed: f.Managed, Monitored: f.Monitored,
		Query: nilIfEmpty(f.Query), ActiveRuns: f.ActiveRuns, Ids: nilIfNoIDs(f.IDs),
		CursorName: cursorNameToPg(cursor, cursorName), CursorID: cursorIDToPg(cursor, cursorID),
		RowLimit: int32(limit + 1), //nolint:gosec // limit is clamped to MaxListLimit (MaxListIDs with an id filter) by Service.ListHosts before it ever reaches here
	})
	if err != nil {
		return nil, "", fmt.Errorf("list hosts: %w", err)
	}
	hosts := make([]Host, len(rows))
	for i, r := range rows {
		h, err := fromHostRow(r)
		if err != nil {
			return nil, "", err
		}
		hosts[i] = h
	}
	next := ""
	if len(hosts) > limit {
		last := hosts[limit-1]
		next = EncodeCursor(last.Name, last.ID)
		hosts = hosts[:limit]
	}
	return hosts, next, nil
}

// ListHostsPage implements Store: the default order (name ascending) takes
// the index-friendly query, every other key the whitelisted CASE ordering.
func (s *SQLStore) ListHostsPage(ctx context.Context, orgID uuid.UUID, f ListFilter, p paging.Page) ([]Host, int, error) {
	switch p.Sort {
	case SortName, SortZone, SortManaged, SortMonitored, SortLastSeen, SortActiveRuns:
	default:
		return nil, 0, fmt.Errorf("%w: unknown sort key %q", ErrInvalidInput, p.Sort)
	}
	zone, query, ids := uuidPtrToPg(f.ZoneID), nilIfEmpty(f.Query), nilIfNoIDs(f.IDs)
	offset, limit := int32(p.Offset()), int32(p.Size) //nolint:gosec // paging.Page.Offset is capped at paging.MaxPage*100 and the size is one of paging.Sizes, so both fit an int32
	var rows []gen.Host
	var err error
	if p.Sort == SortName && !p.Desc {
		rows, err = s.q.ListHostsPage(ctx, gen.ListHostsPageParams{
			OrgID: orgID, ZoneID: zone, Managed: f.Managed, Monitored: f.Monitored, Query: query, ActiveRuns: f.ActiveRuns, Ids: ids,
			RowOffset: offset, RowLimit: limit,
		})
	} else {
		rows, err = s.q.ListHostsPageSorted(ctx, gen.ListHostsPageSortedParams{
			OrgID: orgID, ZoneID: zone, Managed: f.Managed, Monitored: f.Monitored, Query: query, ActiveRuns: f.ActiveRuns, Ids: ids,
			SortKey: p.Sort, SortDesc: p.Desc, RowOffset: offset, RowLimit: limit,
		})
	}
	if err != nil {
		return nil, 0, fmt.Errorf("list hosts: %w", err)
	}
	total, err := s.q.CountHosts(ctx, gen.CountHostsParams{
		OrgID: orgID, ZoneID: zone, Managed: f.Managed, Monitored: f.Monitored, Query: query, ActiveRuns: f.ActiveRuns, Ids: ids,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("count hosts: %w", err)
	}
	out := make([]Host, len(rows))
	for i, r := range rows {
		if out[i], err = fromHostRow(r); err != nil {
			return nil, 0, err
		}
	}
	return out, int(total), nil
}

// ActiveRuns implements Store.
func (s *SQLStore) ActiveRuns(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]int, error) {
	rows, err := s.q.ActiveRunsForHosts(ctx, gen.ActiveRunsForHostsParams{OrgID: orgID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("count active runs: %w", err)
	}
	out := make(map[uuid.UUID]int, len(rows))
	for _, r := range rows {
		out[r.HostID] = int(r.Runs)
	}
	return out, nil
}

// ListAllHosts returns every host of orgID ordered by name, unpaginated, for
// the inventory renderer (see ListAllHosts's own comment,
// internal/db/queries/hosts.sql).
// GetHostForUpdate implements Store.
func (s *SQLStore) GetHostForUpdate(ctx context.Context, orgID, id uuid.UUID) (Host, error) {
	row, err := s.q.GetHostForUpdate(ctx, gen.GetHostForUpdateParams{ID: id, OrgID: orgID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Host{}, ErrNotFound
	}
	if err != nil {
		return Host{}, fmt.Errorf("get host for update: %w", err)
	}
	return fromHostRow(row)
}

// GetRoute implements Store.
func (s *SQLStore) GetRoute(ctx context.Context, orgID, hostID uuid.UUID) (Route, error) {
	row, err := s.q.GetHostRoute(ctx, gen.GetHostRouteParams{OrgID: orgID, HostID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{Port: 22, JumpMode: "inherit"}, nil
	}
	if err != nil {
		return Route{}, fmt.Errorf("get host route: %w", err)
	}
	return Route{User: row.Username, Port: int(row.Port), Credential: row.CredentialName, JumpMode: row.BastionMode, JumpHost: row.BastionName}, nil
}

// GetJump implements Store.
func (s *SQLStore) GetJump(ctx context.Context, orgID, hostID uuid.UUID) (Jump, error) {
	row, err := s.q.GetHostSSH(ctx, gen.GetHostSSHParams{OrgID: orgID, HostID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Jump{Mode: "inherit"}, nil
	}
	if err != nil {
		return Jump{}, fmt.Errorf("get host jump host: %w", err)
	}
	return Jump{Mode: row.BastionMode, BastionID: db.UUIDPtr(row.BastionID)}, nil
}

// InTx implements Store: db.WithWriteTx.
func (s *SQLStore) InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error {
	return s.db.WithWriteTx(ctx, orgID, fn)
}

// ListScopeHosts implements Store: every host of orgID with its id, name,
// zone and managed flag only.
func (s *SQLStore) ListScopeHosts(ctx context.Context, orgID uuid.UUID) ([]Host, error) {
	rows, err := s.q.ListScopeHosts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list scope hosts: %w", err)
	}
	out := make([]Host, len(rows))
	for i, r := range rows {
		out[i] = Host{ID: r.ID, OrgID: orgID, Name: r.Name, ZoneID: r.ZoneID, Managed: r.Managed}
	}
	return out, nil
}

func (s *SQLStore) ListAllHosts(ctx context.Context, orgID uuid.UUID) ([]Host, error) {
	rows, err := s.q.ListAllHosts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list all hosts: %w", err)
	}
	out := make([]Host, len(rows))
	for i, r := range rows {
		h, err := fromHostRow(r)
		if err != nil {
			return nil, err
		}
		out[i] = h
	}
	return out, nil
}

// ListHostsByIDs returns those of ids that name a host of orgID, ordered by
// name, in one statement (see ListHostsByIDs,
// internal/db/queries/hosts.sql).
func (s *SQLStore) ListHostsByIDs(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]Host, error) {
	rows, err := s.q.ListHostsByIDs(ctx, gen.ListHostsByIDsParams{OrgID: orgID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("list hosts by id: %w", err)
	}
	out := make([]Host, len(rows))
	for i, r := range rows {
		h, err := fromHostRow(r)
		if err != nil {
			return nil, err
		}
		out[i] = h
	}
	return out, nil
}

func fromHostRow(r gen.Host) (Host, error) {
	var facts map[string]any
	if len(r.Facts) > 0 {
		if err := json.Unmarshal(r.Facts, &facts); err != nil {
			return Host{}, err
		}
	}
	return Host{
		ID: r.ID, OrgID: r.OrgID, ZoneID: r.ZoneID, Name: r.Name, Address: r.Address,
		Managed: r.Managed, Monitored: r.Monitored, Facts: facts,
		LastSeenAt: fromPgTimestamptz(r.LastSeenAt), CreatedAt: r.CreatedAt,
		Revision: r.Revision, Kind: Kind(r.Kind),
	}, nil
}

func marshalFacts(m map[string]any) ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func fromPgTimestamptz(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func uuidPtrToPg(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// cursorNameToPg and cursorIDToPg return an unset pgtype value for an empty
// cursor string (the "first page" case — DecodeCursor already reported
// cursorName/cursorID as the zero value for that case, but the SQL query
// tests for "cursor param IS NULL", so an unset pgtype.Valid/*string nil is
// what actually disables the WHERE clause's cursor condition, not a
// zero-but-valid empty string), mirroring audit.SQLStore's
// cursorToPg/cursorIDToPg.
func cursorNameToPg(cursor, name string) *string {
	if cursor == "" {
		return nil
	}
	return &name
}

func cursorIDToPg(cursor string, id uuid.UUID) pgtype.UUID {
	if cursor == "" {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

// nilIfNoIDs maps an empty id filter to nil, which the queries read as "no
// filter" (an empty array would match nothing).
func nilIfNoIDs(ids []uuid.UUID) []uuid.UUID {
	if len(ids) == 0 {
		return nil
	}
	return ids
}
