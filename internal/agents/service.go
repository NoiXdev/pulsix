// Package agents is the host-agent registry (v0.3a, spec §8): which hosts
// run a Pulsix agent, which client certificate each one authenticates
// with, and the enrollment tokens new agents redeem. It mirrors the worker
// identity machinery of migration 00027 (internal/workers) with the
// agent-specific token semantics: a token may be pre-bound to a host or
// let its first claim create one, and it may be multi-use (a staging token
// enrolling a fleet). The gRPC interceptor (Task 7) resolves every
// presented agent certificate serial here; a revoked certificate or a
// replaced registration is refused.
package agents

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/clock"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/restoremark"
)

// Sentinel errors mapped to HTTP / gRPC status by the transport layers.
var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	// ErrTokenInvalid covers unknown, used-up, expired and wrong-secret
	// tokens alike: the caller cannot tell which.
	ErrTokenInvalid = errors.New("enrollment token invalid")
	// ErrTokenConflict means the claim's host-side step failed on a name
	// the provisioner already carries (a host with the resolved name
	// exists in the organization) — a conflict, not a refusal.
	ErrTokenConflict = errors.New("host name already in use")
)

// AgentTTL is how long a token is valid by default shape (the caller
// passes ExpiresAt explicitly; the worker side pins one hour).
const AgentTTL = time.Hour

// Agent is a registered host agent. CertSerial is the serial the agent
// authenticated with (GetBySerial) or its registration's serial.
type Agent struct {
	HostID     uuid.UUID
	OrgID      uuid.UUID
	AgentName  string
	CertSerial string
	LastSeen   *time.Time
	Version    string
	CreatedAt  time.Time
	// CertNotBefore/CertNotAfter is the validity window of CertSerial's
	// certificate — display data for the Agents page and the host's Agent
	// card. Register carries it in from the issued leaf; reads fill only
	// CertNotAfter (what the GUI shows), and it is nil for a row written
	// before migration 00039 that the backfill could not reach.
	CertNotBefore time.Time
	CertNotAfter  *time.Time
	// CertPublicKeySHA256 is the hex SHA-256 of CertSerial's certificate's
	// public key (KeyFingerprint), written with the certificate row;
	// reads leave it empty.
	CertPublicKeySHA256 string
	// HostName is the host's name, read along with the agent so the
	// Agents page can name its rows without resolving every host id.
	HostName string
	// Secrets is the agent's latest report on its local secrets file,
	// written by Heartbeat; reads fill it, Register ignores it.
	Secrets SecretsReport
	// LocalChecks is the agent's latest report on the checks defined in
	// its agent.yaml (backlog 3.5a), written by Heartbeat together with
	// Secrets; reads fill it, Register ignores it.
	LocalChecks LocalChecksReport
	// Config is the latest configuration comparison, written by
	// RecordConfigCheck; reads fill it, Register ignores it (and resets
	// the stored one).
	Config ConfigCheck
	// HeartbeatInterval is the heartbeat interval the agent reported at
	// the start of its stream (RecordHeartbeatInterval, backlog 3.58), nil
	// when it never reported one; it sizes the agent's online window
	// (OnlineWindow). Reads fill it, Register ignores it (and keeps the
	// stored one: the agent reports it again on its next stream).
	HeartbeatInterval *time.Duration
	// ProbesSupported is the heartbeat's probes_supported flag (written by
	// Heartbeat with the rest of the report): whether the agent probes other hosts for the
	// manager. False for an agent older than probe vantages (3.13a) and
	// for one whose agent.yaml turns probing off (3.82). Reads fill it.
	ProbesSupported bool
	// StatusPage is the heartbeat's status page mode (backlog 3.132): nil
	// when the agent never reported one (older than the page, or no
	// heartbeat since it enrolled). Reads fill it.
	StatusPage *string
	// Drops is what the agent last reported it dropped from its disconnect
	// buffers since it started (backlog 3.27): nil when it never reported
	// (older than the count, or no heartbeat since it enrolled), which is
	// not zero. LastCheckLoss is its latest loss of check results, kept
	// across the agent's restarts; nil when none was reported. Reads fill
	// both.
	Drops         *DropTotals
	LastCheckLoss *CheckLoss
}

// StatusPageMode is whether an agent's local status page is on, and where,
// as its heartbeat reports it (backlog 3.132).
type StatusPageMode string

// The modes; anything else, and the empty mode, is stored as unknown.
const (
	StatusPageOff      StatusPageMode = "off"
	StatusPageLoopback StatusPageMode = "loopback"
	StatusPageNetwork  StatusPageMode = "network"
	StatusPageFailed   StatusPageMode = "failed"
)

// stored is the mode as the column holds it: nil for unknown.
func (m StatusPageMode) stored() *string {
	switch m {
	case StatusPageOff, StatusPageLoopback, StatusPageNetwork, StatusPageFailed:
		s := string(m)
		return &s
	}
	return nil
}

// Names are the display names of an agent's organization and host, which
// the manager sends back on a heartbeat's ack for the agent's status page.
type Names struct {
	Org  string
	Host string
}

// Registration is one enrollment's or renewal's identity as the registry
// records it: which host now runs which agent, under which certificate
// serial, and the window that certificate is valid in.
type Registration struct {
	OrgID     uuid.UUID
	HostID    uuid.UUID
	AgentName string
	Version   string
	Serial    string
	NotBefore time.Time
	NotAfter  time.Time
	// PublicKeySHA256 is the issued leaf's KeyFingerprint: certificate
	// adoption after a restore only accepts a certificate for the same key
	// (backlog 7.47).
	PublicKeySHA256 string
}

// AgentIdentity is the org-unscoped serial lookup's answer: which
// organization and host the serial belongs to, and whether its certificate
// has been revoked. Task 7's interceptor decides on Revoked; Serial echoes
// the serial the lookup resolved by (the stream's Touch is by serial).
type AgentIdentity struct {
	Serial   string
	OrgID    uuid.UUID
	HostID   uuid.UUID
	Name     string
	Version  string
	Revoked  bool
	LastSeen *time.Time
}

// Token is a pending agent enrollment record (the stored half; the secret
// itself never comes back).
type Token struct {
	ID        uuid.UUID
	OrgID     uuid.UUID
	ZoneID    uuid.UUID
	HostID    *uuid.UUID
	NameHint  string
	MaxUses   int
	Uses      int
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedBy *uuid.UUID
	CreatedAt time.Time
	// JobID is the run whose claim minted the token (spec 2026-11-25 B,
	// MintJobTokens); nil for a token a person created.
	JobID *uuid.UUID
	// RolloutLinkID is the rollout link whose pairing exchange minted the
	// token (backlog 3.137b, MintRolloutToken); its claim hands the device
	// to the link (RolloutEnroller). nil for every other token.
	RolloutLinkID *uuid.UUID
}

// TokenInput is the caller-supplied shape for creating an enrollment
// token. HostID set binds the token to that host (the claim takes its
// identity); nil lets the first claim create the host, named by NameHint
// or the presenter. MaxUses below 1 or above 100 is refused (the column's
// CHECK); ExpiresAt must lie in the future.
type TokenInput struct {
	ZoneID    uuid.UUID
	HostID    *uuid.UUID
	NameHint  string
	MaxUses   int
	ExpiresAt time.Time
	CreatedBy *uuid.UUID
}

// ClaimResult is the outcome of a successful Claim: the host the agent now
// belongs to, whether this claim created it, and — for a created host — the
// name it was created under (token name hint, else the presenter-provided
// name; Task 7's gRPC layer names the certificate the same way). A bound
// host keeps its own name, so Name is empty there.
type ClaimResult struct {
	HostID  uuid.UUID
	Created bool
	Name    string
	// Rollout is the device a rollout link's token enrolled (backlog
	// 3.137b); nil for every other claim.
	Rollout *RolloutDevice
}

// RolloutDevice is the device a rollout link's claim created.
type RolloutDevice struct {
	LinkID   uuid.UUID
	LinkName string
	// Waiting reports that the device waits for a person's approval.
	Waiting bool
}

// RolloutEnroller creates the device a rollout link's token enrols
// (internal/rollout, wired in internal/app): the claim hands it the
// token's link instead of creating a host itself. It runs on the claim's
// transaction-bound context, so the device commits and rolls back with the
// claim. A link that no longer takes devices is ErrTokenInvalid, a host
// name another claim took meanwhile ErrTokenConflict.
type RolloutEnroller interface {
	EnrolDevice(ctx context.Context, orgID, linkID uuid.UUID, presented string) (hostID uuid.UUID, name string, device RolloutDevice, err error)
}

// StreamCutter ends an agent's open streams (agentapi's StreamRegistry,
// wired post-construction with SetRevokeHook — the same shape as the
// workers' StreamCloser). Streams are keyed by host id: it is the stable
// revocation handle across certificate renewals, and Revoke is host-scoped.
type StreamCutter interface {
	CloseHost(hostID uuid.UUID) int
}

// CAPinner is the slice of the CA a created enrollment token needs: the
// SHA-256 of the manager's own CA certificate. It travels inside the
// token, and the enrolling agent pins the manager's chain against it on
// its first connection (internal/agent's pinned dial) — a token without
// it cannot enrol anything, which is why CreateToken refuses to mint one.
type CAPinner interface {
	CAPin() [32]byte
}

// HostProvisioner is the narrow slice of the hosts service Claim needs:
// resolve a bound host inside the organization, create an unbound claim's
// host in the token's zone, and flip the claimed host's monitored
// capability — enrollment is what makes a host monitored, and the flip
// runs inside the claim's transaction (the closure's context is
// transaction-bound, so a store-backed implementation commits and rolls
// back with the claim). The implementation is hosts.Service, wired in
// app.Build; this package depends only on the port, so its own tests run
// against a fake. It does import internal/hosts for one thing — mapping
// that service's sentinel errors (a taken name) onto its own — which is a
// dependency on hosts' error values, not on its surface.
type HostProvisioner interface {
	GetHost(ctx context.Context, orgID, hostID uuid.UUID) error
	CreateHost(ctx context.Context, orgID, zoneID uuid.UUID, name string) (uuid.UUID, error)
	SetMonitored(ctx context.Context, orgID, hostID uuid.UUID) error
}

// Store persists agents, their certificates and enrollment tokens.
// GetBySerial and Touch run outside any org scope (the gRPC interceptor
// has none).
type Store interface {
	CreateToken(ctx context.Context, t Token, secretHash []byte) (Token, error)
	ListTokens(ctx context.Context, orgID uuid.UUID, now time.Time) ([]Token, error)
	RevokeToken(ctx context.Context, orgID, id uuid.UUID) error
	// RevokeJobTokens deletes the unused tokens minted for jobID and
	// reports how many (a used one keeps its row).
	RevokeJobTokens(ctx context.Context, orgID, jobID uuid.UUID) (int, error)
	// EnrollmentOrg resolves the token's organization, org-unscoped (the
	// id is the token's public half). Task 7's unauthenticated Enroll
	// resolves the org for its transaction and audit record with this;
	// an unknown token is ErrTokenInvalid.
	EnrollmentOrg(ctx context.Context, id uuid.UUID) (uuid.UUID, error)
	// Claim locks the token row for orgID, runs fn and, on success,
	// consumes one use with a conditional UPDATE in the same transaction;
	// 0 affected rows (exhausted / expired at now / withdrawn / unknown) is
	// ErrTokenInvalid. now is the manager's clock, the one that wrote the
	// expiry (backlog 2.165); the store reads it under the row lock, after
	// fn, so a claim that waited for the lock is judged at the time it
	// consumes the use. fn receives the transaction-bound context, so host
	// work it does through other stores joins the claim's atomicity.
	Claim(ctx context.Context, orgID, id uuid.UUID, now func() time.Time, fn func(ctx context.Context, t Token, secretHash []byte) error) error
	// Register replaces the host's active agent in one transaction: the
	// previous serial is revoked, the row upserted.
	Register(ctx context.Context, a Agent) error
	// Renew is Register for a certificate renewal: it fails with
	// ErrNotFound, changing nothing, unless fromSerial is still the host's
	// live certificate when the transaction runs. It keeps the agent's
	// secrets and local checks reports, which Register starts over.
	Renew(ctx context.Context, a Agent, fromSerial string) error
	// GetBySerial resolves a presented serial without an organization
	// filter; ErrNotFound when unknown.
	GetBySerial(ctx context.Context, serial string) (AgentIdentity, error)
	// RestoreWindow reads the last restore's window, outside any org scope
	// and without a lock; nil when no usable restore marker exists.
	RestoreWindow(ctx context.Context) (*restoremark.Window, error)
	// AdoptCertificate locks every agent row named a.AgentName in
	// a.OrgID, hands what it read to allow and, when allow returns nil,
	// registers a for that row's host the way Register does unless it is
	// already the host's live certificate — one transaction. No such row,
	// more than one, or a's serial registered elsewhere or revoked, is
	// ErrNotFound. a carries the org, agent name, serial, validity window
	// and key fingerprint; host and version come from the locked row.
	AdoptCertificate(ctx context.Context, a Agent, allow func(AdoptionState) error) (AgentIdentity, error)
	// Touch records a heartbeat by serial, org-unscoped, leaving the
	// stored secrets report as it is (the stream's open and ingest pacing
	// carry none).
	Touch(ctx context.Context, serial, version string) error
	// Heartbeat is Touch for a heartbeat message: last_seen, version, the
	// secrets report, the local checks report, the probes_supported flag
	// (migration 00098) and the status page mode (00138; nil is unknown)
	// in one statement, org-unscoped. A report that is not Known stores
	// "unknown" (NULL), replacing any earlier one. It answers with the
	// names of the agent's organization and host; an unknown serial writes
	// nothing and answers no names, without an error.
	// The result drops (00144, backlog 3.27) are written with it: absent
	// totals as NULL, an absent loss keeps the stored one.
	Heartbeat(ctx context.Context, serial, version string, secrets SecretsReport, local LocalChecksReport, probesSupported bool, statusPage *string, drops ResultDrops) (Names, error)
	// LocalChecksByHosts reads the local checks reports of the listed
	// hosts' agents, org-scoped; a host without an agent has no entry.
	LocalChecksByHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]LocalChecksReport, error)
	// HostsWithAgent names the listed hosts of orgID that run an agent.
	HostsWithAgent(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]bool, error)
	// RecordConfigCheck stores one configuration comparison by serial,
	// org-unscoped: the row changes only when reported or expected differ
	// from the stored ones or the stored check is older than
	// configCheckRewrite. An unknown serial writes nothing and is no
	// error.
	RecordConfigCheck(ctx context.Context, serial, reported, expected string) error
	// ProbeCapableAgents lists the organization's agents that report
	// probes_supported, with their last heartbeat and reported heartbeat
	// interval, ordered by host id.
	ProbeCapableAgents(ctx context.Context, orgID uuid.UUID) ([]ProbeCapable, error)
	// RecordHeartbeatInterval stores the agent's reported heartbeat
	// interval by serial, org-unscoped (nil: not reported); it writes only
	// on change, and an unknown serial writes nothing.
	RecordHeartbeatInterval(ctx context.Context, serial string, interval *time.Duration) error
	List(ctx context.Context, orgID uuid.UUID) ([]Agent, error)
	// GetByHost is one host's active agent, org-scoped; ErrNotFound when
	// the host runs none (never enrolled, or revoked).
	GetByHost(ctx context.Context, orgID, hostID uuid.UUID) (Agent, error)
	// Revoke marks every certificate of the host's agent revoked and
	// removes the host_agents row in one transaction. It does NOT touch
	// hosts.monitored: the caller owns that flip (the API layer sets
	// monitored=false when the last agent of the host is gone).
	Revoke(ctx context.Context, orgID, hostID uuid.UUID) error
	// RecordFacts (Task 8) merges agent-reported facts into hosts.facts
	// and re-applies the automatic tags, in ONE org-bound transaction.
	// Reported keys replace their previous values, keys the agent did
	// not report survive (stale facts from an older agent version stay
	// visible) while the merged set stays at or under MaxStoredFacts
	// keys — over it, the reported set replaces the stored one; the
	// three automatic tags (os, arch, virt) upsert with
	// source='fact', skipping any key that carries a manual row — a
	// manual tag always wins, and once it is removed the next push
	// re-applies the fact. ErrNotFound when the host does not exist in
	// orgID (or belongs to another organization — invisible, not
	// forbidden). Validation of the bounds themselves is the service's
	// job (RecordFacts below); the store receives only well-bounded maps.
	RecordFacts(ctx context.Context, orgID, hostID uuid.UUID, facts map[string]string) error
}

// Service implements the agent registry.
type Service struct {
	store       Store
	provisioner HostProvisioner
	now         func() time.Time
	rand        io.Reader
	// streams is the revocation hook (SetRevokeHook); nil leaves a
	// revocation at the registry rows.
	streams StreamCutter
	// ca supplies the fingerprint a created token carries; without it
	// CreateToken refuses (see CAPinner).
	ca CAPinner
	// rollout creates a rollout link's device (WithRollout); nil refuses
	// a link's token.
	rollout RolloutEnroller
	// log takes the heartbeat's notes on local checks it dropped.
	log *slog.Logger
	// drops dedupes those notes: one per change of an agent's dropped set.
	drops dropLog
}

// Option configures a Service.
type Option func(*Service)

// WithProvisioner wires the host resolution/creation port claim needs.
func WithProvisioner(p HostProvisioner) Option { return func(s *Service) { s.provisioner = p } }

// WithRollout wires the rollout links' device creation (backlog 3.137b).
func WithRollout(r RolloutEnroller) Option { return func(s *Service) { s.rollout = r } }

// SetRollout wires it after construction (the rollout service is built
// on this one).
func (s *Service) SetRollout(r RolloutEnroller) { s.rollout = r }

// WithCA wires the CA whose fingerprint created tokens carry.
func WithCA(p CAPinner) Option { return func(s *Service) { s.ca = p } }

// WithClock injects the clock (tests).
// A nil clock, or one that returns the zero time, panics (clock.Checked).
func WithClock(now func() time.Time) Option {
	now = clock.Checked("agents", now)
	return func(s *Service) { s.now = now }
}

// WithLogger sets the logger the service writes its log lines to, in place
// of slog.Default(); nil keeps the default.
func WithLogger(l *slog.Logger) Option {
	return func(s *Service) {
		if l != nil {
			s.log = l
		}
	}
}

// WithRand injects the entropy source for ids and enrollment secrets.
func WithRand(r io.Reader) Option { return func(s *Service) { s.rand = r } }

// SetRevokeHook wires the stream cutter a revocation triggers
// (post-construction, like the workers' SetRevokeHooks). nil is a no-op.
func (s *Service) SetRevokeHook(c StreamCutter) { s.streams = c }

// NewService wires the store; claim needs WithProvisioner.
func NewService(store Store, opts ...Option) *Service {
	s := &Service{store: store, now: time.Now, rand: rand.Reader, log: slog.Default()}
	for _, o := range opts {
		o(s)
	}
	return s
}

// CreateToken creates an enrollment token and returns it printed ONCE —
// only SHA-256(secret) is stored. Zone must be validated by the caller
// (the API layer holds the zone list, agents does not).
func (s *Service) CreateToken(ctx context.Context, orgID uuid.UUID, in TokenInput) (enrolltoken.Token, error) {
	return s.createToken(ctx, orgID, in, tokenOrigin{})
}

// tokenOrigin is what minted a token besides a person: a run (JobID) or a
// rollout link's pairing exchange (RolloutLinkID).
type tokenOrigin struct {
	jobID, rolloutLinkID *uuid.UUID
}

// MintRolloutToken mints the single-use token a rollout link's pairing
// exchange hands out (backlog 3.137b): unbound, no name hint (the agent
// presents its device name), in the link's zone, bound to the link. It
// runs on the exchange's transaction-bound context.
func (s *Service) MintRolloutToken(ctx context.Context, orgID, linkID, zoneID uuid.UUID, expiresAt time.Time) (string, error) {
	tok, err := s.createToken(ctx, orgID, TokenInput{ZoneID: zoneID, MaxUses: 1, ExpiresAt: expiresAt}, tokenOrigin{rolloutLinkID: &linkID})
	if err != nil {
		return "", err
	}
	return enrolltoken.AgentString(tok), nil
}

// createToken is CreateToken with its origin.
func (s *Service) createToken(ctx context.Context, orgID uuid.UUID, in TokenInput, origin tokenOrigin) (enrolltoken.Token, error) {
	if s.ca == nil {
		return enrolltoken.Token{}, errors.New("agents: create token: service was built without WithCA")
	}
	if in.ZoneID == uuid.Nil {
		return enrolltoken.Token{}, fmt.Errorf("%w: zone is required", ErrInvalidInput)
	}
	if in.MaxUses < 1 || in.MaxUses > 100 {
		return enrolltoken.Token{}, fmt.Errorf("%w: max_uses must be between 1 and 100", ErrInvalidInput)
	}
	if !in.ExpiresAt.After(s.now()) {
		return enrolltoken.Token{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidInput)
	}
	// The hint becomes the host's name at claim time and is printed into the
	// install command, so it must satisfy both rules up front (backlog 3.50).
	if in.NameHint != "" {
		if !hosts.ValidName(in.NameHint) {
			return enrolltoken.Token{}, fmt.Errorf("%w: name_hint must be a valid host name (lower-case letters, digits, dots and hyphens; not starting or ending with a dot or hyphen)", ErrInvalidInput)
		}
		if err := ca.CheckAgentName(in.NameHint); err != nil {
			return enrolltoken.Token{}, fmt.Errorf("%w: name_hint must be 1-64 characters", ErrInvalidInput)
		}
	}
	secret := make([]byte, 32)
	if _, err := io.ReadFull(s.rand, secret); err != nil {
		return enrolltoken.Token{}, fmt.Errorf("draw enrollment secret: %w", err)
	}
	hash := sha256.Sum256(secret)
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		return enrolltoken.Token{}, err
	}
	// Taken before the store write, like the worker side: a CA that is
	// wired but not initialised panics inside CAPin, and asking after the
	// insert would leave a pending token row behind that panic — one that
	// nothing can ever redeem.
	pin := s.ca.CAPin()
	t := Token{
		ID: id, OrgID: orgID, ZoneID: in.ZoneID, HostID: in.HostID, NameHint: in.NameHint,
		MaxUses: in.MaxUses, ExpiresAt: in.ExpiresAt, CreatedBy: in.CreatedBy, CreatedAt: s.now(), JobID: origin.jobID,
		RolloutLinkID: origin.rolloutLinkID,
	}
	stored, err := s.store.CreateToken(ctx, t, hash[:])
	if err != nil {
		return enrolltoken.Token{}, err
	}
	// The pin travels inside the token: it is what lets the agent trust
	// this manager's CA on a connection it has no certificate for yet.
	return enrolltoken.Token{ID: stored.ID, Secret: secret, CAPin: pin}, nil
}

// ListTokens returns orgID's pending (unused-up, unexpired) tokens.
func (s *Service) ListTokens(ctx context.Context, orgID uuid.UUID) ([]Token, error) {
	return s.store.ListTokens(ctx, orgID, s.now())
}

// RevokeToken deletes a pending token before it is redeemed (worker
// semantics: a used token is already gone from the pending list and
// therefore cannot be revoked again — ErrNotFound).
func (s *Service) RevokeToken(ctx context.Context, orgID, id uuid.UUID) error {
	return s.store.RevokeToken(ctx, orgID, id)
}

// ClaimToken redeems one use of a token for orgID. The hash is verified in
// constant time; the use is consumed by the store's conditional UPDATE
// inside the claim transaction, so two concurrent claims of the last use
// cannot both win. A token of another organization reads as unknown. Host
// binding: HostID set → it must exist in the organization (else
// ErrNotFound, the use is NOT consumed — the failure rolls the transaction
// back); HostID nil → the host is created, named by the token's NameHint,
// else the presenter-provided name; neither present is ErrInvalidInput. A
// name the provisioner reports as taken is ErrTokenConflict. Either way
// the claimed host's monitored capability flips to true inside the claim
// transaction (the provisioner's SetMonitored, on the transaction-bound
// context) — enrollment is what makes a host monitored.
func (s *Service) ClaimToken(ctx context.Context, orgID uuid.UUID, token enrolltoken.Token, name string) (ClaimResult, error) {
	if s.provisioner == nil {
		return ClaimResult{}, errors.New("agents: claim: service was built without WithProvisioner")
	}
	var hostID uuid.UUID
	created := false
	resolvedName := ""
	var rollout *RolloutDevice
	// The expiry is judged under the row lock: here on the closure's own
	// reading of the clock, and by the store's guard on a reading taken
	// after the closure, so a claim that waited for another's lock cannot
	// consume a use past the expiry (backlog 2.165 fix round 1).
	err := s.store.Claim(ctx, orgID, token.ID, s.now, func(ctx context.Context, t Token, secretHash []byte) error {
		sum := sha256.Sum256(token.Secret)
		if subtle.ConstantTimeCompare(sum[:], secretHash) != 1 || t.UsedAt != nil || !s.now().Before(t.ExpiresAt) {
			return ErrTokenInvalid
		}
		if t.RolloutLinkID != nil {
			// A rollout link's token: the link creates the device (a
			// client host, waiting or monitored as the link says).
			if s.rollout == nil {
				return ErrTokenInvalid
			}
			id, devName, dev, err := s.rollout.EnrolDevice(ctx, t.OrgID, *t.RolloutLinkID, name)
			if err != nil {
				return err
			}
			hostID, created, resolvedName = id, true, devName
			rollout = &dev
			return nil
		}
		if t.HostID != nil {
			if err := s.provisioner.GetHost(ctx, t.OrgID, *t.HostID); err != nil {
				if errors.Is(err, hosts.ErrNotFound) {
					// A bound host that does not exist (or belongs to
					// another organization) is refused as not-found; the
					// whole claim — use not consumed — rolls back.
					return ErrNotFound
				}
				return err
			}
			hostID = *t.HostID
			if err := s.provisioner.SetMonitored(ctx, t.OrgID, hostID); err != nil {
				return fmt.Errorf("flip host monitored: %w", err)
			}
			return nil
		}
		hostName := t.NameHint
		if hostName == "" {
			hostName = name
		}
		if hostName == "" {
			return fmt.Errorf("%w: token carries no name hint and none was presented", ErrInvalidInput)
		}
		// The resolved name becomes both the host's name and the agent
		// certificate's common name, so it must fit the certificate's
		// 1-64-rune shape — refused here, inside the claim, so an over-long
		// hint or name burns nothing (the transaction rolls back).
		if err := ca.CheckAgentName(hostName); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		id, err := s.provisioner.CreateHost(ctx, t.OrgID, t.ZoneID, hostName)
		if err != nil {
			switch {
			case errors.Is(err, hosts.ErrNameTaken):
				return ErrTokenConflict
			case errors.Is(err, hosts.ErrInvalidInput):
				return fmt.Errorf("%w: %s", ErrInvalidInput, err)
			}
			return err
		}
		hostID, created, resolvedName = id, true, hostName
		if err := s.provisioner.SetMonitored(ctx, t.OrgID, hostID); err != nil {
			return fmt.Errorf("flip host monitored: %w", err)
		}
		return nil
	})
	// The store owns the unknown-token refusal (ErrTokenInvalid); the
	// closure's own sentinels — ErrTokenInvalid for the dead token,
	// ErrNotFound for a vanished bound host, ErrTokenConflict for a taken
	// name — pass through unchanged.
	if err != nil {
		return ClaimResult{}, err
	}
	return ClaimResult{HostID: hostID, Created: created, Name: resolvedName, Rollout: rollout}, nil
}

// EnrollmentOrg resolves the organization an enrollment token belongs to
// (org-unscoped; the id is the token's public half). Task 7's
// unauthenticated Enroll resolves the org for its transaction and audit
// record with this before claiming.
func (s *Service) EnrollmentOrg(ctx context.Context, tokenID uuid.UUID) (uuid.UUID, error) {
	return s.store.EnrollmentOrg(ctx, tokenID)
}

// Register records a newly enrolled agent as its host's active one and
// issues the identity: the certificate row is written and any previous
// serial of the host is revoked, all in the store's single transaction.
func (s *Service) Register(ctx context.Context, r Registration) error {
	a, err := r.agent()
	if err != nil {
		return err
	}
	return s.store.Register(ctx, a)
}

// Renew records a renewed certificate the way Register does, but only
// while fromSerial — the serial the renewing agent authenticated with — is
// still the host's live certificate. The gRPC interceptor checked that
// before the call; a revocation committing in between used to let the
// renewal put the revoked agent back (backlog 7.18), so the store checks
// it again inside the swap's transaction. ErrNotFound means the agent was
// revoked or replaced meanwhile.
func (s *Service) Renew(ctx context.Context, r Registration, fromSerial string) error {
	if fromSerial == "" {
		return fmt.Errorf("%w: the renewed serial is required", ErrInvalidInput)
	}
	a, err := r.agent()
	if err != nil {
		return err
	}
	return s.store.Renew(ctx, a, fromSerial)
}

// agent validates a registration and maps it onto the stored agent.
func (r Registration) agent() (Agent, error) {
	if r.AgentName == "" {
		return Agent{}, fmt.Errorf("%w: agent name is required", ErrInvalidInput)
	}
	if r.Serial == "" {
		return Agent{}, fmt.Errorf("%w: certificate serial is required", ErrInvalidInput)
	}
	if r.NotAfter.IsZero() || !r.NotAfter.After(r.NotBefore) {
		return Agent{}, fmt.Errorf("%w: the certificate validity window is required (not_before < not_after)", ErrInvalidInput)
	}
	notAfter := r.NotAfter
	return Agent{
		HostID: r.HostID, OrgID: r.OrgID, AgentName: r.AgentName, CertSerial: r.Serial, Version: boundVersion(r.Version),
		CertNotBefore: r.NotBefore, CertNotAfter: &notAfter, CertPublicKeySHA256: r.PublicKeySHA256,
	}, nil
}

// GetBySerial is the gRPC authentication path: the presented serial's
// identity, org-unscoped, with the interceptor deciding on Revoked rather
// than this service (the renewal path needs to tell a live serial from a
// revoked one).
//
// Two different answers mean "revoked", and which one a caller gets
// depends on how the serial was retired: a serial replaced by a
// re-enrollment keeps its row and comes back with Revoked true, while
// Revoke deletes the host's agent row, so its serials resolve to nothing
// and come back as ErrNotFound. Both refuse the caller; only a diagnostic
// reading them apart needs to know the difference.
func (s *Service) GetBySerial(ctx context.Context, serial string) (AgentIdentity, error) {
	if serial == "" {
		return AgentIdentity{}, ErrNotFound
	}
	id, err := s.store.GetBySerial(ctx, serial)
	if err != nil {
		return AgentIdentity{}, err
	}
	id.Serial = serial
	return id, nil
}

// Touch records a heartbeat: last_seen becomes now, version the agent's
// self-reported build.
func (s *Service) Touch(ctx context.Context, serial, version string) error {
	return s.store.Touch(ctx, serial, boundVersion(version))
}

// HeartbeatReport is what one heartbeat message says about the agent: its
// build, its secrets report, its local checks report and whether it can
// probe other hosts' checks (ProbesSupported), as sent.
type HeartbeatReport struct {
	Version            string
	SecretNames        []string
	SecretsState       string
	LocalChecks        []LocalCheckInput
	LocalCheckProblems []string
	ProbesSupported    bool
	// StatusPage is the agent's status page mode; an unknown or empty one
	// is stored as unknown.
	StatusPage StatusPageMode
	// Drops is the agent's report on its dropped results; nil from an
	// agent older than it (backlog 3.27).
	Drops *DropsInput
}

// Heartbeat records a heartbeat message: last_seen becomes now, version
// the agent's self-reported build, and the secrets and local checks
// reports replace the stored ones — bounded and validated first
// (secretsReportOf, localChecksReportOf), so whatever the agent sent, only
// well-formed names, one bounded line of state, checks the agent could run
// and a short list of bounded problems are stored. Each local check
// dropped is logged by key and reason, never its params, once per change
// of the agent's dropped set, and is listed among the local check
// problems. An agent that sends no secrets state (older than agent.yaml)
// is stored as unknown in both reports.
func (s *Service) Heartbeat(ctx context.Context, serial string, r HeartbeatReport) error {
	_, err := s.RecordHeartbeat(ctx, serial, r)
	return err
}

// RecordHeartbeat is Heartbeat that also answers with the names of the
// agent's organization and host, read by the same statement (backlog
// 3.132); an unknown serial answers no names.
func (s *Service) RecordHeartbeat(ctx context.Context, serial string, r HeartbeatReport) (Names, error) {
	local, dropped := localChecksReportOf(r.SecretsState, r.LocalChecks, r.LocalCheckProblems)
	if s.drops.changed(serial, dropped) {
		logDroppedLocalChecks(ctx, s.log, serial, dropped)
	}
	return s.store.Heartbeat(ctx, serial, boundVersion(r.Version), secretsReportOf(r.SecretNames, r.SecretsState), local,
		r.ProbesSupported, r.StatusPage.stored(), resultDropsOf(r.Drops, s.now()))
}

// List returns orgID's agents ordered by agent name.
func (s *Service) List(ctx context.Context, orgID uuid.UUID) ([]Agent, error) {
	return s.store.List(ctx, orgID)
}

// View is one agent as the GUI shows it: the registry row plus the
// staleness verdict (see OnlineWindow). The host's name rides along so the
// Agents page can name its rows without a second query.
type View struct {
	Agent
	Online bool
}

// ListView is the Agents page's read: every agent of the organization
// with its staleness verdict.
func (s *Service) ListView(ctx context.Context, orgID uuid.UUID) ([]View, error) {
	list, err := s.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]View, len(list))
	for i, a := range list {
		out[i] = View{Agent: a, Online: isOnline(a.LastSeen, a.HeartbeatInterval, now)}
	}
	return out, nil
}

// ViewByHost is the host detail card's read: the host's agent with the
// same verdict, ErrNotFound when the host runs none.
func (s *Service) ViewByHost(ctx context.Context, orgID, hostID uuid.UUID) (View, error) {
	a, err := s.GetByHost(ctx, orgID, hostID)
	if err != nil {
		return View{}, err
	}
	return View{Agent: a, Online: isOnline(a.LastSeen, a.HeartbeatInterval, s.now())}, nil
}

// ProbeCapable is an agent that reports probes_supported: its host and its
// last heartbeat (nil when it never reported).
type ProbeCapable struct {
	HostID   uuid.UUID
	LastSeen *time.Time
	// HeartbeatInterval is the agent's reported heartbeat interval, nil
	// when it never reported one (OnlineWindow).
	HeartbeatInterval *time.Duration
}

// OnlineProbeAgents is the host ids of the organization's agents that
// report probes_supported and are online (the rule of the Agents page,
// isOnline): the candidates for probe assignments.
func (s *Service) OnlineProbeAgents(ctx context.Context, orgID uuid.UUID) ([]uuid.UUID, error) {
	capable, err := s.store.ProbeCapableAgents(ctx, orgID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]uuid.UUID, 0, len(capable))
	for _, c := range capable {
		if isOnline(c.LastSeen, c.HeartbeatInterval, now) {
			out = append(out, c.HostID)
		}
	}
	return out, nil
}

// SecretsByHost is the host's agent's latest secrets report, for the host
// page's missing-secret warnings: a host without an agent has no report,
// which is "unknown", not an error.
func (s *Service) SecretsByHost(ctx context.Context, orgID, hostID uuid.UUID) (SecretsReport, error) {
	a, err := s.store.GetByHost(ctx, orgID, hostID)
	if errors.Is(err, ErrNotFound) {
		return SecretsReport{}, nil
	}
	if err != nil {
		return SecretsReport{}, err
	}
	return a.Secrets, nil
}

// LocalChecksByHost is the host's agent's latest local checks report: a
// host without an agent has no report, which is "unknown", not an error.
// It reads the two local checks columns of the one host (the
// LocalChecksByHosts query), not the whole agent row: it is on the rule
// evaluation's path, once per judged host per pass.
func (s *Service) LocalChecksByHost(ctx context.Context, orgID, hostID uuid.UUID) (LocalChecksReport, error) {
	reports, err := s.store.LocalChecksByHosts(ctx, orgID, []uuid.UUID{hostID})
	if err != nil {
		return LocalChecksReport{}, err
	}
	return reports[hostID], nil
}

// LocalChecksByHosts is LocalChecksByHost for several hosts in one read,
// for the check resolution of an organization or a group of hosts: a host
// without an agent has no entry, so a lookup reads it as unknown.
func (s *Service) LocalChecksByHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]LocalChecksReport, error) {
	if len(hostIDs) == 0 {
		return map[uuid.UUID]LocalChecksReport{}, nil
	}
	return s.store.LocalChecksByHosts(ctx, orgID, hostIDs)
}

// HostsWithAgent names the listed hosts that run an agent; a host without
// one, or of another organization, has no entry. A run of a template with
// agent enrollment enrols the others (spec 2026-11-25 assistant API gaps,
// B).
func (s *Service) HostsWithAgent(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	if len(hostIDs) == 0 {
		return map[uuid.UUID]bool{}, nil
	}
	return s.store.HostsWithAgent(ctx, orgID, hostIDs)
}

// GetByHost is the host detail card's read: the host's active agent, or
// ErrNotFound when it runs none — a host of another organization is
// invisible the same way.
func (s *Service) GetByHost(ctx context.Context, orgID, hostID uuid.UUID) (Agent, error) {
	return s.store.GetByHost(ctx, orgID, hostID)
}

// Revoke ends an agent: every certificate serial the host's agent held is
// marked revoked (the interceptor refuses them from then on), the
// host_agents row is removed, and the agent's open streams are cut (the
// SetRevokeHook port; nil leaves the cut to nothing). hosts.monitored is
// NOT flipped here — the caller owns that flip (documented on Store.Revoke).
func (s *Service) Revoke(ctx context.Context, orgID, hostID uuid.UUID) error {
	if err := s.store.Revoke(ctx, orgID, hostID); err != nil {
		return err
	}
	if s.streams != nil {
		s.streams.CloseHost(hostID)
	}
	return nil
}
