package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore implements Store with sqlc queries on *db.DB. host_agents,
// agent_certificates and agent_enrollments carry row-level security
// (migration 00037/00038), so gRPC-path writes bind the agent's org
// explicitly — the same posture internal/workers' SQLStore documents.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

func (s *SQLStore) CreateToken(ctx context.Context, t Token, secretHash []byte) (Token, error) {
	row, err := s.q.CreateAgentEnrollment(ctx, gen.CreateAgentEnrollmentParams{
		ID: t.ID, OrgID: t.OrgID, ZoneID: t.ZoneID, HostID: db.NullUUID(t.HostID),
		NameHint: nullText(t.NameHint), SecretHash: secretHash, MaxUses: int32(t.MaxUses), //nolint:gosec // 1..100, checked by the service
		ExpiresAt: t.ExpiresAt, CreatedBy: db.NullUUID(t.CreatedBy), JobID: db.NullUUID(t.JobID),
		RolloutLinkID: db.NullUUID(t.RolloutLinkID),
	})
	if err != nil {
		if db.IsForeignKeyViolation(err) {
			// The composite foreign keys enforce zone and host ownership
			// at the source: a stale id reads as invalid input, exactly
			// like the API layer's own zone check.
			return Token{}, fmt.Errorf("%w: %s does not exist in the organization", ErrInvalidInput, fkSubject(db.ConstraintName(err)))
		}
		return Token{}, fmt.Errorf("create enrollment: %w", err)
	}
	return toToken(row), nil
}

// fkSubject names the referenced table a constraint guards ("zone",
// "host"), for the create-token error message.
func fkSubject(constraint string) string {
	switch {
	case strings.Contains(constraint, "zone"):
		return "zone"
	case strings.Contains(constraint, "host"):
		return "host"
	}
	return "target"
}

func (s *SQLStore) ListTokens(ctx context.Context, orgID uuid.UUID, now time.Time) ([]Token, error) {
	rows, err := s.q.ListPendingAgentEnrollments(ctx, gen.ListPendingAgentEnrollmentsParams{OrgID: orgID, Now: now})
	if err != nil {
		return nil, fmt.Errorf("list enrollments: %w", err)
	}
	out := make([]Token, len(rows))
	for i, r := range rows {
		out[i] = toToken(r)
	}
	return out, nil
}

func (s *SQLStore) RevokeToken(ctx context.Context, orgID, id uuid.UUID) error {
	n, err := s.q.DeleteAgentEnrollment(ctx, gen.DeleteAgentEnrollmentParams{OrgID: orgID, ID: id})
	if err != nil {
		return fmt.Errorf("delete enrollment: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeJobTokens deletes the unused tokens minted for jobID.
func (s *SQLStore) RevokeJobTokens(ctx context.Context, orgID, jobID uuid.UUID) (int, error) {
	n, err := s.q.DeleteUnusedJobAgentEnrollments(ctx, gen.DeleteUnusedJobAgentEnrollmentsParams{
		OrgID: orgID, JobID: pgtype.UUID{Bytes: jobID, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("revoke job enrollments: %w", err)
	}
	return int(n), nil
}

// EnrollmentOrg resolves the token's organization, org-unscoped (the id is
// the token's public half). An unknown token is ErrTokenInvalid.
func (s *SQLStore) EnrollmentOrg(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	orgID, err := s.q.GetAgentEnrollmentOrg(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrTokenInvalid
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("find enrollment: %w", err)
	}
	return orgID, nil
}

// Claim locks the enrollment row for orgID, runs fn and, when it succeeds,
// consumes one use with the store's conditional UPDATE — one transaction. A
// concurrent second claim blocks on the row lock and then finds the guard
// unmatchable (exhausted, or expired at now(), the manager's clock that
// wrote the expiry, read under the lock after fn; backlog 2.165). fn
// receives the transaction-bound context so host work it does through
// other stores joins this transaction's atomicity. An unknown token, or
// one that belongs to another organization, is ErrTokenInvalid directly —
// ErrNotFound stays reserved for the claim's host-side failures.
func (s *SQLStore) Claim(ctx context.Context, orgID, id uuid.UUID, now func() time.Time, fn func(ctx context.Context, t Token, secretHash []byte) error) error {
	rowOrg, err := s.q.GetAgentEnrollmentOrg(ctx, id) // unscoped: the id is the lookup key
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTokenInvalid
	}
	if err != nil {
		return fmt.Errorf("find enrollment: %w", err)
	}
	if rowOrg != orgID {
		// A token of another organization is invisible, not forbidden.
		return ErrTokenInvalid
	}
	return s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		row, err := s.q.LockAgentEnrollment(ctx, gen.LockAgentEnrollmentParams{OrgID: orgID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			// Withdrawn between GetAgentEnrollmentOrg and here: the same
			// refusal, so a revoke racing a claim never surfaces a raw
			// error.
			return ErrTokenInvalid
		}
		if err != nil {
			return fmt.Errorf("lock enrollment: %w", err)
		}
		if err := fn(ctx, toToken(row), row.SecretHash); err != nil {
			return err
		}
		// The use-count guard: a conditional UPDATE, not the closure
		// above. 0 rows means another claim consumed the last use (or the
		// expiry lapsed at now) after the lock was taken but before this
		// statement ran; the whole
		// transaction — including any host the provisioner just created —
		// rolls back.
		n, err := s.q.ConsumeAgentEnrollmentUse(ctx, gen.ConsumeAgentEnrollmentUseParams{OrgID: orgID, ID: id, Now: now()})
		if err != nil {
			return fmt.Errorf("consume enrollment use: %w", err)
		}
		if n == 0 {
			return ErrTokenInvalid
		}
		return nil
	})
}

// Register replaces the host's active agent in one transaction: the
// previous serial is revoked, the row upserted, the new certificate row
// inserted.
func (s *SQLStore) Register(ctx context.Context, a Agent) error {
	return s.d.WithWriteTx(ctx, a.OrgID, func(ctx context.Context) error {
		return s.register(ctx, a, false)
	})
}

// Renew is Register for a certificate renewal: in the same transaction it
// first locks the serial the agent renews from and requires it to be the
// host's live certificate, ErrNotFound otherwise — revoked meanwhile, or
// already replaced (backlog 7.18). Unlike Register it keeps the agent's
// secrets and local checks reports: the renewing agent is the one that
// sent them.
func (s *SQLStore) Renew(ctx context.Context, a Agent, fromSerial string) error {
	return s.d.WithWriteTx(ctx, a.OrgID, func(ctx context.Context) error {
		n, err := s.q.LockLiveAgentCertificate(ctx, gen.LockLiveAgentCertificateParams{
			Serial: fromSerial, OrgID: a.OrgID, HostID: a.HostID,
		})
		if err != nil {
			return fmt.Errorf("lock renewed agent certificate: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return s.register(ctx, a, true)
	})
}

// register is Register's and Renew's shared body, inside their
// transaction; keepReports keeps the stored secrets and local checks
// reports (a renewal) instead of starting them over (UpsertHostAgent).
func (s *SQLStore) register(ctx context.Context, a Agent, keepReports bool) error {
	if _, err := s.q.UpsertHostAgent(ctx, gen.UpsertHostAgentParams{
		HostID: a.HostID, OrgID: a.OrgID, AgentName: a.AgentName, CertSerial: a.CertSerial, Version: a.Version,
		ReconnectGapSeconds: reconnectGap.Seconds(), KeepReports: keepReports,
	}); err != nil {
		return fmt.Errorf("upsert agent: %w", err)
	}
	if err := s.q.RevokeAgentCertificates(ctx, gen.RevokeAgentCertificatesParams{OrgID: a.OrgID, HostID: a.HostID}); err != nil {
		return fmt.Errorf("revoke previous agent certificate: %w", err)
	}
	notAfter := time.Time{}
	if a.CertNotAfter != nil {
		notAfter = *a.CertNotAfter
	}
	if err := s.q.InsertAgentCertificate(ctx, gen.InsertAgentCertificateParams{
		Serial: a.CertSerial, OrgID: a.OrgID, HostID: a.HostID,
		NotBefore:       pgtype.Timestamptz{Time: a.CertNotBefore, Valid: !a.CertNotBefore.IsZero()},
		NotAfter:        pgtype.Timestamptz{Time: notAfter, Valid: !notAfter.IsZero()},
		PublicKeySha256: nullText(a.CertPublicKeySHA256),
	}); err != nil {
		return fmt.Errorf("insert agent certificate: %w", err)
	}
	return nil
}

// GetBySerial resolves a presented serial without any organization filter:
// the gRPC interceptor has no org context, and the serial is the primary
// key of agent_certificates.
func (s *SQLStore) GetBySerial(ctx context.Context, serial string) (AgentIdentity, error) {
	row, err := s.q.LookupAgentSerial(ctx, serial)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentIdentity{}, ErrNotFound
	}
	if err != nil {
		return AgentIdentity{}, fmt.Errorf("look up agent serial: %w", err)
	}
	return toIdentity(row), nil
}

// toIdentity maps a serial lookup's row onto the interceptor's identity.
func toIdentity(row gen.LookupAgentSerialRow) AgentIdentity {
	return AgentIdentity{
		OrgID: row.OrgID, HostID: row.HostID, Name: row.AgentName, Version: row.Version,
		Revoked: row.CertRevokedAt.Valid, LastSeen: db.TimePtr(row.LastSeen),
	}
}

// reconnectGap is how long an agent may stay silent and still count as
// connected without a break: a touch or heartbeat that follows the
// previous one by more than this starts a new connection
// (host_agents.connected_since, backlog 3.12c), which the item expiry
// counts only after checks.MaxInterval plus a margin (internal/checks'
// agentCountsAfter); a registration (renewal or re-enrollment) within it
// keeps the start. It equals checks.MaxInterval (24 h). A shorter gap
// would reset the start of a host that is silent for a while every day —
// powered off at night, say — so its agent would never count and a quiet
// check key's items would never expire. The 3.12c bug needs an outage
// longer than PULSIX_ITEM_EXPIRY, whose minimum is 48 h, so a 24 h gap
// still resets the start for it.
const reconnectGap = 24 * time.Hour

// Touch writes last_seen and version, the connection start (reconnectGap)
// and the online period's start (backlog 3.57), which a gap longer than
// the agent's own online window (OnlineWindow, computed per row from its
// stored heartbeat interval) or than DisconnectBufferWindow, whichever is
// shorter, restarts.
func (s *SQLStore) Touch(ctx context.Context, serial, version string) error {
	if err := s.q.TouchAgentBySerial(ctx, gen.TouchAgentBySerialParams{
		Serial: serial, Version: version, ReconnectGapSeconds: reconnectGap.Seconds(),
		OnlineWindowFloorSeconds: OnlineWindowFloor.Seconds(), HeartbeatsPerOnlineWindow: HeartbeatsPerOnlineWindow,
		BufferWindowSeconds: DisconnectBufferWindow.Seconds(),
	}); err != nil {
		return fmt.Errorf("touch agent: %w", err)
	}
	return nil
}

// Heartbeat writes last_seen, version, the secrets report, the local
// checks report, the connection start (Touch's rule, reconnectGap) and the
// online period's start (Touch's rule, OnlineWindow) in one statement. An
// unknown report writes NULL to its columns; a known one writes its names,
// checks and problems as (possibly empty, never NULL) arrays. The status
// page mode (backlog 3.132) is written as given, nil as NULL. The same
// statement reads the organization's and host's names; an unknown serial
// writes nothing and answers none, without an error.
func (s *SQLStore) Heartbeat(ctx context.Context, serial, version string, secrets SecretsReport, local LocalChecksReport, probesSupported bool, statusPage *string, drops ResultDrops) (Names, error) {
	p := gen.RecordAgentHeartbeatParams{
		Serial: serial, Version: version, ProbesSupported: probesSupported, StatusPage: statusPage,
		ReconnectGapSeconds:      reconnectGap.Seconds(),
		OnlineWindowFloorSeconds: OnlineWindowFloor.Seconds(), HeartbeatsPerOnlineWindow: HeartbeatsPerOnlineWindow,
		BufferWindowSeconds: DisconnectBufferWindow.Seconds(),
	}
	if secrets.Known {
		names := secrets.Names
		if names == nil {
			names = []string{}
		}
		state := secrets.State
		p.SecretNames, p.SecretsState = names, &state
	}
	checks, problems, err := localChecksColumns(local)
	if err != nil {
		return Names{}, fmt.Errorf("record agent heartbeat: %w", err)
	}
	p.LocalChecks, p.LocalCheckProblems = checks, problems
	setDropsParams(&p, drops)
	row, err := s.q.RecordAgentHeartbeat(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return Names{}, nil // an unknown serial: nothing written, as before
	}
	if err != nil {
		return Names{}, fmt.Errorf("record agent heartbeat: %w", err)
	}
	return Names{Org: row.OrgName, Host: row.HostName}, nil
}

// setDropsParams writes a validated report into the heartbeat statement's
// parameters; an absent part stays NULL.
func setDropsParams(p *gen.RecordAgentHeartbeatParams, d ResultDrops) {
	if t := d.Totals; t != nil {
		p.ResultDropsSince = pgtype.Timestamptz{Time: t.Since, Valid: true}
		p.DroppedCheckResults, p.DroppedProbeResults = &t.CheckResults, &t.ProbeResults
	}
	if l := d.Loss; l != nil {
		p.CheckLossCount = &l.Count
		p.CheckLossOldest = pgtype.Timestamptz{Time: l.Oldest, Valid: true}
		p.CheckLossNewest = pgtype.Timestamptz{Time: l.Newest, Valid: true}
	}
}

// dropsFromRow reads the six columns back: totals when the start is set
// (the heartbeat writes the three together), a loss when its count is
// (the migration's CHECK keeps the loss's three together).
func dropsFromRow(h gen.HostAgent) (*DropTotals, *CheckLoss) {
	var totals *DropTotals
	if h.ResultDropsSince.Valid {
		totals = &DropTotals{Since: h.ResultDropsSince.Time, CheckResults: derefCount(h.DroppedCheckResults),
			ProbeResults: derefCount(h.DroppedProbeResults)}
	}
	var loss *CheckLoss
	if h.CheckLossCount != nil && h.CheckLossOldest.Valid && h.CheckLossNewest.Valid {
		loss = &CheckLoss{Count: *h.CheckLossCount, Oldest: h.CheckLossOldest.Time, Newest: h.CheckLossNewest.Time}
	}
	return totals, loss
}

func derefCount(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

// configCheckRewrite is how old a stored configuration check may grow
// before an unchanged comparison writes it again (backlog 3.13c): long
// enough that a steady agent's heartbeats add no row write each, short
// enough that config_checked_at still says the check is recent.
const configCheckRewrite = 10 * time.Minute

// RecordConfigCheck writes one comparison; the query itself decides
// whether the row changes (RecordAgentConfigCheck, agents.sql).
func (s *SQLStore) RecordConfigCheck(ctx context.Context, serial, reported, expected string) error {
	if err := s.q.RecordAgentConfigCheck(ctx, gen.RecordAgentConfigCheckParams{
		Serial: serial, ConfigVersion: reported, ConfigExpected: expected,
		RewriteAfterSeconds: configCheckRewrite.Seconds(),
	}); err != nil {
		return fmt.Errorf("record agent config check: %w", err)
	}
	return nil
}

func (s *SQLStore) List(ctx context.Context, orgID uuid.UUID) ([]Agent, error) {
	rows, err := s.q.ListHostAgents(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	out := make([]Agent, len(rows))
	for i, r := range rows {
		a, err := toAgent(r.HostAgent, r.CertNotAfter, r.HostName)
		if err != nil {
			return nil, fmt.Errorf("list agents: %w", err)
		}
		out[i] = a
	}
	return out, nil
}

// toAgent maps one host_agents row plus its certificate's expiry (the
// LEFT JOIN's column, absent for a row the 00039 backfill could not
// reach) onto the domain type.
func toAgent(h gen.HostAgent, certNotAfter pgtype.Timestamptz, hostName string) (Agent, error) {
	a := Agent{
		HostID: h.HostID, OrgID: h.OrgID, AgentName: h.AgentName, CertSerial: h.CertSerial,
		LastSeen: db.TimePtr(h.LastSeen), Version: h.Version, CreatedAt: h.CreatedAt, HostName: hostName,
		HeartbeatInterval: intervalOf(h.HeartbeatIntervalS), ProbesSupported: h.ProbesSupported,
		StatusPage: h.StatusPage,
	}
	a.Drops, a.LastCheckLoss = dropsFromRow(h)
	if certNotAfter.Valid {
		t := certNotAfter.Time
		a.CertNotAfter = &t
	}
	a.Secrets = secretsFromRow(h.SecretNames, h.SecretsState)
	a.Config = configFromRow(h.ConfigVersion, h.ConfigExpected, h.ConfigCheckedAt)
	local, err := localChecksFromRow(h.LocalChecks, h.LocalCheckProblems)
	if err != nil {
		return Agent{}, fmt.Errorf("agent of host %s: %w", h.HostID, err)
	}
	a.LocalChecks = local
	return a, nil
}

// configFromRow reads the three check columns: the time decides whether a
// comparison was stored at all (RecordConfigCheck writes all three, a
// re-enrollment resets all three).
func configFromRow(reported, expected *string, checkedAt pgtype.Timestamptz) ConfigCheck {
	if !checkedAt.Valid {
		return ConfigCheck{}
	}
	return ConfigCheck{Known: true, Reported: derefText(reported), Expected: derefText(expected), CheckedAt: checkedAt.Time}
}

// secretsFromRow reads the two report columns: the state decides whether
// there is a report at all (Heartbeat writes both or neither), and a known
// report's names are never nil — the GUI tells "none" from "unknown" by
// that.
func secretsFromRow(names []string, state *string) SecretsReport {
	if state == nil {
		return SecretsReport{}
	}
	if names == nil {
		names = []string{}
	}
	return SecretsReport{Known: true, Names: names, State: *state}
}

// GetByHost is one host's active agent, with its certificate's expiry.
func (s *SQLStore) GetByHost(ctx context.Context, orgID, hostID uuid.UUID) (Agent, error) {
	row, err := s.q.GetHostAgent(ctx, gen.GetHostAgentParams{OrgID: orgID, HostID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("get host agent: %w", err)
	}
	a, err := toAgent(row.HostAgent, row.CertNotAfter, row.HostName)
	if err != nil {
		return Agent{}, fmt.Errorf("get host agent: %w", err)
	}
	return a, nil
}

// Revoke marks every certificate of the host's agent revoked and removes
// the host_agents row, in one transaction bound to the organization.
func (s *SQLStore) Revoke(ctx context.Context, orgID, hostID uuid.UUID) error {
	return s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.q.RevokeAgentCertificates(ctx, gen.RevokeAgentCertificatesParams{OrgID: orgID, HostID: hostID}); err != nil {
			return fmt.Errorf("revoke agent certificates: %w", err)
		}
		n, err := s.q.DeleteHostAgent(ctx, gen.DeleteHostAgentParams{OrgID: orgID, HostID: hostID})
		if err != nil {
			return fmt.Errorf("delete agent: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RecordFacts merges the reported facts into hosts.facts and re-applies
// the automatic tags, in one org-bound transaction (the service contract
// is on Store.RecordFacts; the merge/tag semantics are documented there
// and on the queries themselves).
func (s *SQLStore) RecordFacts(ctx context.Context, orgID, hostID uuid.UUID, facts map[string]string) error {
	return s.d.WithWriteTx(ctx, orgID, func(ctx context.Context) error {
		payload, err := json.Marshal(facts)
		if err != nil {
			return fmt.Errorf("encode facts: %w", err)
		}
		n, err := s.q.UpsertHostFacts(ctx, gen.UpsertHostFactsParams{
			OrgID: orgID, HostID: hostID, Facts: payload, MaxKeys: MaxStoredFacts,
		})
		if err != nil {
			return fmt.Errorf("merge host facts: %w", err)
		}
		if n == 0 {
			// The host does not exist in this organization (or belongs
			// to another one) — invisible, not forbidden, the same
			// contract hosts.GetHost carries.
			return ErrNotFound
		}
		for _, key := range factTagKeys {
			value, ok := facts[key]
			if !ok || value == "" {
				continue // no fact, no tag (and no deletion: the merge never removes)
			}
			if err := s.q.UpsertFactTag(ctx, gen.UpsertFactTagParams{
				OrgID: orgID, HostID: hostID, Key: key, Value: value,
			}); err != nil {
				return fmt.Errorf("upsert fact tag: %w", err)
			}
		}
		return nil
	})
}

func toToken(r gen.AgentEnrollment) Token {
	return Token{
		ID: r.ID, OrgID: r.OrgID, ZoneID: r.ZoneID, HostID: db.UUIDPtr(r.HostID),
		NameHint: derefText(r.NameHint), MaxUses: int(r.MaxUses), Uses: int(r.Uses),
		ExpiresAt: r.ExpiresAt, UsedAt: db.TimePtr(r.UsedAt),
		CreatedBy: db.UUIDPtr(r.CreatedBy), CreatedAt: r.CreatedAt, JobID: db.UUIDPtr(r.JobID),
		RolloutLinkID: db.UUIDPtr(r.RolloutLinkID),
	}
}

// nullText / derefText convert between the service's plain string (empty =
// unset) and the nullable name_hint column.
func nullText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
