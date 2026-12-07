package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLTokenStore implements TokenStore with sqlc queries. Unlike
// SQLTOTPStore it needs no transaction — every operation below is a single
// statement — so, like SQLStore and SQLPasskeyStore, it only holds
// *gen.Queries.
type SQLTokenStore struct{ q *gen.Queries }

// NewSQLTokenStore builds the store on d itself, never on its raw pool, so
// every statement runs inside the organization bound to the request context
// (db.WithOrgScope) and row-level security confines it to that
// organization's tokens. Resolving a presented token by its hash runs before
// any organization is known and so stays instance-level by design.
func NewSQLTokenStore(d *db.DB) *SQLTokenStore { return &SQLTokenStore{q: gen.New(d)} }

func (s *SQLTokenStore) Insert(ctx context.Context, t Token, secretHash []byte) error {
	if err := s.q.InsertAPIToken(ctx, gen.InsertAPITokenParams{
		ID: t.ID, UserID: t.UserID, OrgID: t.OrgID, Name: t.Name, Role: gen.OrgRole(t.Role),
		SecretHash: secretHash, ExpiresAt: toPgTimestamptz(t.ExpiresAt),
		Kind: string(kindOrAPI(t.Kind)), Areas: t.Areas,
	}); err != nil {
		return fmt.Errorf("insert token: %w", err)
	}
	return nil
}

// GetByHash maps pgx.ErrNoRows to ErrNotFound and nothing else: the query
// itself already applies the revoked/expiry filter (see tokens.sql), so a
// row scan failure that is not "no rows" is a genuine infrastructure
// problem that must propagate, not be folded into "unknown token" (see
// TokenStore.GetByHash and Resolve's fail-closed handling of this error).
//
// now is passed into the query itself (tokens.sql's expires_at > $2), not
// discarded in favor of the database's own now(): the interface's contract
// is "usable as of now", and the caller's injected clock is what "now"
// means throughout Tokens — the in-memory fake honours it the same way
// (see token_test.go's TestTokenExpiry and this file's
// TestSQLTokenStoreGetByHashUsesInjectedNow).
func (s *SQLTokenStore) GetByHash(ctx context.Context, secretHash []byte, now time.Time) (Token, bool, error) {
	row, err := s.q.GetAPITokenByHash(ctx, gen.GetAPITokenByHashParams{SecretHash: secretHash, Now: now})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Token{}, false, ErrNotFound
		}
		return Token{}, false, fmt.Errorf("get token by hash: %w", err)
	}
	return Token{
		ID: row.ID, UserID: row.UserID, OrgID: row.OrgID, Name: row.Name, Role: string(row.Role),
		ExpiresAt: fromPgTimestamptz(row.ExpiresAt), LastUsedAt: fromPgTimestamptz(row.LastUsedAt), CreatedAt: row.CreatedAt,
		Kind: TokenKind(row.Kind), Areas: row.Areas,
	}, row.InstanceAdmin, nil
}

// Usable reports whether id is still usable as of now, with GetByHash's
// own filter.
func (s *SQLTokenStore) Usable(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	ok, err := s.q.APITokenUsable(ctx, gen.APITokenUsableParams{ID: id, Now: now})
	if err != nil {
		return false, fmt.Errorf("check token usable: %w", err)
	}
	return ok, nil
}

func (s *SQLTokenStore) ListForOrg(ctx context.Context, orgID uuid.UUID) ([]Token, error) {
	rows, err := s.q.ListAPITokensForOrg(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	out := make([]Token, len(rows))
	for i, row := range rows {
		out[i] = Token{
			ID: row.ID, UserID: row.UserID, OrgID: row.OrgID, Name: row.Name, Role: string(row.Role),
			ExpiresAt: fromPgTimestamptz(row.ExpiresAt), LastUsedAt: fromPgTimestamptz(row.LastUsedAt), CreatedAt: row.CreatedAt,
			Kind: TokenKind(row.Kind), Areas: row.Areas,
		}
	}
	return out, nil
}

// Get returns the non-revoked token id of orgID, expired or not.
func (s *SQLTokenStore) Get(ctx context.Context, orgID, id uuid.UUID) (Token, error) {
	row, err := s.q.GetAPITokenForOrg(ctx, gen.GetAPITokenForOrgParams{ID: id, OrgID: orgID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Token{}, ErrNotFound
		}
		return Token{}, fmt.Errorf("get token: %w", err)
	}
	return Token{
		ID: row.ID, UserID: row.UserID, OrgID: row.OrgID, Name: row.Name, Role: string(row.Role),
		ExpiresAt: fromPgTimestamptz(row.ExpiresAt), LastUsedAt: fromPgTimestamptz(row.LastUsedAt), CreatedAt: row.CreatedAt,
		Kind: TokenKind(row.Kind), Areas: row.Areas,
	}, nil
}

// Update changes name, areas and expiry of a token that is neither revoked
// nor expired as of now. A row the statement does not match (unknown, other
// org, revoked, expired) is ErrNotFound; the kind/areas CHECK refuses nil
// areas on an assistant token and areas on an api token.
func (s *SQLTokenStore) Update(ctx context.Context, orgID, id uuid.UUID, name string, areas []string, expiresAt *time.Time, now time.Time) (Token, error) {
	row, err := s.q.UpdateAPIToken(ctx, gen.UpdateAPITokenParams{
		ID: id, OrgID: orgID, Name: name, Areas: areas, ExpiresAt: toPgTimestamptz(expiresAt), Now: now,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Token{}, ErrNotFound
		}
		return Token{}, fmt.Errorf("update token: %w", err)
	}
	return Token{
		ID: row.ID, UserID: row.UserID, OrgID: row.OrgID, Name: row.Name, Role: string(row.Role),
		ExpiresAt: fromPgTimestamptz(row.ExpiresAt), LastUsedAt: fromPgTimestamptz(row.LastUsedAt), CreatedAt: row.CreatedAt,
		Kind: TokenKind(row.Kind), Areas: row.Areas,
	}, nil
}

// Revoke returns ErrNotFound when no matching, not-yet-revoked row exists
// for id within orgID, so a caller can never mistake "nothing happened" for
// success — the same guarantee SQLPasskeyStore.DeleteCredential gives.
func (s *SQLTokenStore) Revoke(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := s.q.RevokeAPIToken(ctx, gen.RevokeAPITokenParams{ID: id, OrgID: orgID})
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchLastUsed writes last_used_at at most once per minute per token:
// the UPDATE's own WHERE clause (tokens.sql, backlog 1.22) only matches
// rows whose last_used_at is still NULL or older than the database's own
// now() minus one minute, so repeated resolves inside the window affect
// zero rows. The throttle lives in the statement rather than an in-process
// map — it then holds identically across managers and needs no
// synchronization here — and a zero-row outcome is success (the touch was
// throttled), not an error. The caller-supplied at still supplies the
// written value whenever the predicate admits a write. The comparison is
// between a value this manager wrote and the database's own now(), so
// what it needs is not one shared clock but bounded drift between them:
// a manager running seconds ahead or behind still throttles to roughly a
// minute, which is all the throttle promises.
func (s *SQLTokenStore) TouchLastUsed(ctx context.Context, id uuid.UUID, at time.Time) error {
	if err := s.q.TouchAPIToken(ctx, gen.TouchAPITokenParams{ID: id, LastUsedAt: pgtype.Timestamptz{Time: at, Valid: true}}); err != nil {
		return fmt.Errorf("touch token: %w", err)
	}
	return nil
}

// GetPersonalByHash maps pgx.ErrNoRows to ErrNotFound and nothing else, as
// GetByHash does; now is the caller's clock (personal_tokens.sql).
func (s *SQLTokenStore) GetPersonalByHash(ctx context.Context, secretHash []byte, now time.Time) (PersonalToken, error) {
	row, err := s.q.GetPersonalTokenByHash(ctx, gen.GetPersonalTokenByHashParams{SecretHash: secretHash, Now: now})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PersonalToken{}, ErrNotFound
		}
		return PersonalToken{}, fmt.Errorf("get personal token by hash: %w", err)
	}
	return PersonalToken{
		ID: row.ID, UserID: row.UserID, Name: row.Name, Kind: TokenKind(row.Kind), Areas: row.Areas,
		ExpiresAt: fromPgTimestamptz(row.ExpiresAt), LastUsedAt: fromPgTimestamptz(row.LastUsedAt), CreatedAt: row.CreatedAt,
	}, nil
}

// PersonalUsable is GetPersonalByHash's filter, by id.
func (s *SQLTokenStore) PersonalUsable(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	ok, err := s.q.PersonalTokenUsable(ctx, gen.PersonalTokenUsableParams{ID: id, Now: now})
	if err != nil {
		return false, fmt.Errorf("check personal token usable: %w", err)
	}
	return ok, nil
}

// TouchPersonalLastUsed stamps the database's own now(), at most once a
// minute (the statement's own predicate, as for TouchLastUsed); a throttled
// touch is success.
func (s *SQLTokenStore) TouchPersonalLastUsed(ctx context.Context, id uuid.UUID) error {
	if err := s.q.TouchPersonalToken(ctx, id); err != nil {
		return fmt.Errorf("touch personal token: %w", err)
	}
	return nil
}

// kindOrAPI maps the zero kind to TokenKindAPI, so a Token built without
// a kind (every caller before assistant tokens) stays an api token.
func kindOrAPI(k TokenKind) TokenKind {
	if k == "" {
		return TokenKindAPI
	}
	return k
}

func toPgTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func fromPgTimestamptz(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}
