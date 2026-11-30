// Package jobs is the job queue (spec §7, backlog 2.11): job templates
// turn into per-zone jobs at enqueue time, zone workers claim them over
// gRPC, stream events while they run and report a terminal status. The
// package splits in two halves with deliberately different scoping:
//
//   - Service and SQLStore are org-scoped, built on *db.DB, so every
//     statement runs inside the request's row-level-security scope.
//   - SQLQueue is the ONE org-unscoped store in the system (plan Global
//     Constraints): a worker claims across organizations, so the claim,
//     event-append, finish and reaper statements run on the raw pool with
//     explicit org_id columns, documented at each statement.
//
// The gRPC server (internal/grpcsrv) consumes the queue through the narrow
// Claimer/EventRecorder/ResultRecorder ports; internal/app adapts.
package jobs

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/paging"
	"github.com/noixdev/pulsix/internal/pb/workerpb"
)

// Sentinel errors mapped to HTTP status by the transport layer.
var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	// ErrEmptyScope means a template's scope resolves to no managed host.
	ErrEmptyScope = errors.New("scope resolves to no host")
	// ErrHostNotInScope means a run narrowed to one host (RunRequest.OnlyHost)
	// names a host the template's scope and effective limit do not target.
	ErrHostNotInScope = errors.New("the host is not among the template's targets")
	// ErrNotRunning means the job is not in a state the operation applies
	// to: cancelling a terminal job, or finishing one that never ran.
	ErrNotRunning = errors.New("job is not running")
	// ErrNothingToRetry means a finished run has no failed or unreachable
	// host to retry.
	ErrNothingToRetry = errors.New("nothing to retry")
	// ErrUnknownStream means no live claim binding exists for the job —
	// the token is unknown, expired, already used, or the job finished.
	ErrUnknownStream = errors.New("no live stream binding for job")
	// ErrInvalidCursor is returned by DecodeCursor for a malformed cursor.
	ErrInvalidCursor = errors.New("jobs: invalid cursor")
	// ErrNoZone means the organization has no "default" zone for a sync_repo
	// job to run in — a wiring gap the startup reconciliation pass
	// (hosts.Service.ReconcileDefaultZones) is supposed to have healed.
	ErrNoZone = errors.New("organization has no default zone")
	// ErrHostKeyChanged means a targeted host's latest connection test
	// reports a changed host key (spec §5 block-on-mismatch): jobs that SSH
	// into the host are refused until a fresh connection test confirms a
	// pinned key again. A run's scope drops such hosts and fails with this
	// error only when none is left; ad-hoc, bootstrap and rotation enqueues
	// refuse as soon as one explicitly targeted host is affected (the error
	// names it).
	// ErrRotationInProgress means the credential already has a rotation
	// group that is not finished (its rotations, verifications or
	// revocations): a second rotation would race the first.
	ErrRotationInProgress = errors.New("a rotation of this credential is still in progress")
	ErrHostKeyChanged     = errors.New("host key changed: jobs are blocked for the host until a connection test confirms its pinned key")
	// ErrTemplateNotReady means the template exists but cannot be run yet:
	// a projection of an installation-owned definition (spec v0.2f) whose
	// playbook has not been registered in this organization. Kept distinct
	// from ErrNotFound — app.templateLookup's own doc comment has the full
	// reasoning — because the template is visibly sitting in the caller's
	// own list; "not found" is what a deleted or mistyped id gets, and
	// reporting the same thing here would be indistinguishable from that to
	// a customer who cannot see why a template they can see does not run.
	ErrTemplateNotReady = errors.New("template is not ready to run")
)

// Kind is what a job does.
type Kind string

// Job kinds. run goes through EnqueueRun (job templates); every other kind
// targets explicit hosts through EnqueueHostJob.
const (
	KindRun            Kind = "run"
	KindAdhoc          Kind = "adhoc"
	KindConnectionTest Kind = "connection_test"
	KindBootstrap      Kind = "bootstrap"
	KindRotateKey      Kind = "rotate_key"
	KindSyncRepo       Kind = "sync_repo"
	// KindRevokeKey removes a rotated credential's previous public key from
	// one target, after the rotation group verified the new key everywhere
	// (final review I1). The finalize step enqueues it; nothing else does.
	KindRevokeKey Kind = "revoke_key"
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	switch k {
	case KindRun, KindAdhoc, KindConnectionTest, KindBootstrap, KindRotateKey, KindSyncRepo, KindRevokeKey:
		return true
	}
	return false
}

// IsHostKind reports whether k targets explicit hosts (everything but run).
func (k Kind) IsHostKind() bool { return k.Valid() && k != KindRun }

// Status is a job's lifecycle state.
type Status string

// Job statuses. queued → running happens in one claim transaction (the
// brief's claimed state is collapsed into running at claim time — see
// ClaimJob's comment in queries/jobs.sql); running → cancelling when an
// operator asks for a cancel; the four Terminal statuses end the run.
// claimed is part of the schema's CHECK for forward compatibility but is
// never persisted by v0.2b.
const (
	StatusQueued     Status = "queued"
	StatusClaimed    Status = "claimed"
	StatusRunning    Status = "running"
	StatusCancelling Status = "cancelling"
	StatusSucceeded  Status = "succeeded"
	StatusFailed     Status = "failed"
	StatusCancelled  Status = "cancelled"
	StatusError      Status = "error"
)

// Valid reports whether s is one of the eight known statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusQueued, StatusClaimed, StatusRunning, StatusCancelling,
		StatusSucceeded, StatusFailed, StatusCancelled, StatusError:
		return true
	}
	return false
}

// Terminal reports whether s ends a run: only these statuses come out of
// Finish, and only they accept a retry.
func (s Status) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusCancelled, StatusError:
		return true
	}
	return false
}

// Trigger names what put the job in the queue. v0.2b enqueues manually
// (manual); the scheduler (system) arrives later.
const (
	TriggerManual = "manual"
	TriggerSystem = "system"
)

// Stats keys the worker reports in its terminal Result (the producer side
// lands with the worker runner, Task 10). failed_hosts and unreachable_hosts
// carry host UUIDs as strings — the worker knows them from the claim
// payload's Connections map — and RetryFailed reads exactly these keys.
const (
	StatsFailedHosts      = "failed_hosts"
	StatsUnreachableHosts = "unreachable_hosts"
)

// Job is one unit of work for a zone worker.
type Job struct {
	ID         uuid.UUID
	OrgID      uuid.UUID
	ZoneID     uuid.UUID
	Kind       Kind
	TemplateID *uuid.UUID
	// HostIDs are the explicit targets of the host kinds; for run jobs the
	// per-zone subset of the template's scope the job covers.
	HostIDs []uuid.UUID
	// HostsExcluded is how many hosts the run REQUEST dropped before any
	// job existed (a schedule's exclude_hosts maintenance guard). It is
	// the request's number, so every job of a run group carries the
	// same one and the group reads it with max() — a zone all of whose
	// hosts were excluded produces no job to carry it (backlog 2.81).
	HostsExcluded int
	Status        Status
	// Attempts counts how often the job was claimed (the claim increments
	// it); the reaper stops requeuing a stale claim at the maximum.
	Attempts int
	// DependsOn names a job that must have succeeded before this one can
	// be claimed; when it ends otherwise, this job is cancelled.
	DependsOn *uuid.UUID
	// RotationCredentialID marks a job of a credential's rotation group.
	RotationCredentialID *uuid.UUID
	WorkerID             *uuid.UUID
	// CancelStopsPlay is the claiming worker's word that a cancel stops
	// the play on it, not only its following of the play (backlog 2.113,
	// migration 00072). False when it said otherwise and when nobody said:
	// never claimed, claimed in process or before the migration, or
	// requeued since.
	CancelStopsPlay bool
	// CheckMode marks a run in Ansible's check mode, a playbook dry run
	// (spec 2026-11-22 §1, migration 00115): set at enqueue from
	// RunOverrides.Check, never changed after.
	CheckMode bool
	// DryRun is a check-mode run's non-secret options (migration 00116),
	// set at enqueue together with CheckMode; nil for every other job.
	DryRun *DryRun
	// PinnedCommit is the commit an approved run runs instead of its
	// repository's branch tip (spec 2026-11-25 A, migration 00123), set at
	// enqueue from RunRequest.PinnedCommit and never changed after; "" for
	// an unpinned run and every other job.
	PinnedCommit string
	// PinnedRepoID is the repository PinnedCommit belongs to: the
	// template's playbook repository at the enqueue (migration 00126); nil
	// without a pin and for a job pinned before the column existed.
	PinnedRepoID *uuid.UUID
	// EnrollHostIDs are the hosts a signed-in person confirmed this run
	// enrols agents on (spec 2026-11-25 B, migration 00127): the approved
	// list of a run request, or the list the person who started a manual
	// run or retry confirmed; set at enqueue from RunRequest.EnrollHostIDs
	// and never changed after. nil is no list, and such a job mints
	// nothing: schedule, webhook and chained runs, dry runs, and runs of a
	// template without agent enrollment. An empty list is a confirmed list
	// with no host on it. The same list is on every job of the run; a job
	// enrols only its own hosts of it.
	EnrollHostIDs []uuid.UUID
	// EnrollTokensMinted is how many enrollment tokens the job's claims
	// minted in all (migration 00128); EnrollTokensUsed how many of them
	// an agent redeemed, read by SQLStore.GetJob only. Counts only: the
	// tokens themselves are never read back.
	EnrollTokensMinted int
	EnrollTokensUsed   int
	// KeepOverrides marks a real run whose limit or extra vars a schedule
	// or a webhook set (RunOverrides.KeepForRetry) and that sets no
	// secret-typed field (backlog 2.55, migration 00153): set at enqueue,
	// never changed after. When such a run ends failed or error, its
	// sealed payload is kept for a retry until OverridesKeptUntil.
	KeepOverrides bool
	// OverridesKeptUntil is when a kept payload is wiped (finished_at +
	// KeptOverridesFor); nil when nothing was kept. A retry never reads
	// the payload past it (Service.KeptOverrides).
	OverridesKeptUntil *time.Time
	// OverridesKeptCap is the latest OverridesKeptUntil may be: the kept
	// time of the run a retry repeats the values of (fix round 1 F4), so a
	// chain of retries keeps them at most KeptOverridesFor after its first
	// failure; nil for the chain's first run.
	OverridesKeptCap *time.Time
	// OverridesSourceRef is the schedule or webhook trigger kept values
	// came from, inherited by the retries that repeat them; when it is
	// deleted, the reaper wipes what its runs kept (fix round 1 F8).
	OverridesSourceRef *uuid.UUID
	ClaimedAt          *time.Time
	StartedAt          *time.Time
	FinishedAt         *time.Time
	Stats              map[string]any
	Error              string
	// RunGroupID groups the per-zone jobs of one trigger, so the run view
	// can show them together and RetryFailed can find its template.
	RunGroupID uuid.UUID
	Trigger    string
	// TriggerRef is the schedule or webhook trigger that started the job;
	// nil for manual and system jobs.
	TriggerRef *uuid.UUID
	ActorID    *uuid.UUID
	CreatedAt  time.Time
	// ActorName, WorkerName and TemplateName are the display names the
	// run view shows for those ids, resolved by SQLStore.GetJob's display
	// joins (empty when the id is NULL or the referenced row is gone — a
	// deleted template reads as no name; the API shows "(deleted)"). They
	// are display-only: nothing writes them back, and every other read
	// leaves them zero.
	ActorName    string
	WorkerName   string
	TemplateName string
	// Payload is the kind-specific JSON. For the host kinds that can carry
	// secrets (bootstrap login, rotation keys) the service seals it with
	// the box before insert and the queue opens it at claim time; the
	// stored form is a base64 JSON string. Never logged, never served.
	Payload json.RawMessage
	// VaultIdentitiesRecorded reports whether ResolvedVaultIdentities was
	// actually written at claim time (backlog 2.91), as opposed to the
	// column simply being empty because there was nothing to decrypt. A run
	// still queued, one claimed before migration 00064 existed, and a job
	// cancelled before it was ever claimed all read false — the only honest
	// answer for those is today's configuration, not a stored one that was
	// never made.
	VaultIdentitiesRecorded bool
	// ResolvedVaultIdentities is the run's vault identity set exactly as
	// claim time resolved it (internal/jobs/queue_sql.go's claim), valid
	// only when VaultIdentitiesRecorded is true. Reading it instead of
	// recomputing from the repository's and template's current
	// configuration is the whole point: an edit made after the run changes
	// nothing this slice says.
	ResolvedVaultIdentities []VaultIdentity
}

// Event is one run event a worker streamed in, as stored in job_events.
type Event struct {
	// Seq is the event's position in the job's log: assigned by the
	// manager at append time, strictly increasing per job across attempts.
	Seq uint64
	// Attempt is the claim attempt that produced the event (jobs.attempts
	// at the time of that claim; 0 for events that predate the counter).
	Attempt int
	Host    string
	Task    string
	State   string
	Payload json.RawMessage
	At      time.Time
}

// JobAAD is the additional data a job's sealed payload is boxed with, so a
// ciphertext copied into another row or organization no longer opens.
func JobAAD(orgID, jobID uuid.UUID) []byte {
	return []byte("job:" + orgID.String() + ":" + jobID.String())
}

// Filter narrows List. A zero Filter matches every job of the organization.
type Filter struct {
	ZoneID *uuid.UUID
	Status *Status
	Kind   *Kind
	// TemplateID narrows to one template's jobs; RunGroupID to one
	// trigger's per-zone group (the run view's grouped-run listing).
	TemplateID *uuid.UUID
	RunGroupID *uuid.UUID
	// PlaybookID narrows to the runs of the templates that use this
	// playbook; a run without a template never matches.
	PlaybookID *uuid.UUID
	// Trigger narrows to one trigger kind (manual, schedule, webhook,
	// system); TriggerRef to the runs one schedule or webhook started.
	Trigger    *string
	TriggerRef *uuid.UUID
	// HostID narrows to the runs that targeted one host (the job's
	// host_ids contain it).
	HostID *uuid.UUID
	// CheckMode, when set, keeps only the dry runs (true) or only the
	// real ones (false).
	CheckMode *bool
	// Active keeps the live runs only: queued, claimed, running or
	// cancelling (the API's status=active).
	Active bool
}

// DefaultListLimit and MaxListLimit bound List's page size, the same
// clamping shape hosts.Service.ListHosts uses.
const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

func clampLimit(limit int) int {
	switch {
	case limit <= 0:
		return DefaultListLimit
	case limit > MaxListLimit:
		return MaxListLimit
	default:
		return limit
	}
}

// EncodeCursor/DecodeCursor are the one keyset-cursor format the store
// implementations use, over (created_at, id) descending — the same shape
// hosts.EncodeCursor gives (name, id). An empty cursor decodes to the zero
// time and uuid.Nil with no error: the "first page" case.
func EncodeCursor(at time.Time, id uuid.UUID) string {
	raw := at.Format(time.RFC3339Nano) + "|" + id.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func DecodeCursor(cursor string) (time.Time, uuid.UUID, error) {
	if cursor == "" {
		return time.Time{}, uuid.Nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, uuid.Nil, ErrInvalidCursor
	}
	// Neither an RFC3339Nano timestamp nor a UUID contains "|", so the
	// first "|" separates the keyset pair.
	atStr, idStr, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, uuid.Nil, ErrInvalidCursor
	}
	at, err := time.Parse(time.RFC3339Nano, atStr)
	if err != nil {
		return time.Time{}, uuid.Nil, ErrInvalidCursor
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return time.Time{}, uuid.Nil, ErrInvalidCursor
	}
	return at, id, nil
}

// Store persists jobs org-scoped. Every lookup that finds nothing returns
// ErrNotFound.
type Store interface {
	// CreateJob inserts one queued job; payload is the (already sealed)
	// kind-specific JSON or nil.
	CreateJob(ctx context.Context, j Job, payload json.RawMessage) error
	GetJob(ctx context.Context, orgID, id uuid.UUID) (Job, error)
	// ListJobs returns a keyset-paginated page ordered by (created_at, id)
	// descending, plus the cursor for the next page (empty when there is
	// none).
	ListJobs(ctx context.Context, orgID uuid.UUID, f Filter, cursor string, limit int) ([]Job, string, error)
	// ListJobsPage returns one offset page of the jobs matching f, ordered
	// by p.Sort (one of the Sort values) with newest first and id as
	// tie-breakers, plus how many jobs match f in all. A page past the end
	// is empty with the right total. An unknown sort key is
	// ErrInvalidInput.
	ListJobsPage(ctx context.Context, orgID uuid.UUID, f Filter, p paging.Page) ([]Job, int, error)
	// CancelJob atomically moves the job out of the cancellable set:
	// queued → cancelled (never shipped, terminal at once), claimed/running
	// → cancelling. ErrNotRunning when no row matched — after the caller's
	// own GetJob that means the job left the cancellable set (or was
	// deleted in between, which is the same "nothing to cancel" answer).
	CancelJob(ctx context.Context, orgID, id uuid.UUID) (Status, error)
	// ListJobEvents returns the job's events matching f (seq > f.After, at
	// most f.Limit, every narrowing applied), ordered by seq, reading only
	// rows stamped at or after since. The org_id filter is what keeps one
	// tenant from reading another's events on the RLS-free job_events
	// table.
	ListJobEvents(ctx context.Context, orgID, jobID uuid.UUID, since time.Time, f EventFilter) ([]Event, error)
	// RecordSyncResult stamps a sync_repo job's terminal outcome onto the
	// repository row it ran for: last_sync carries at, last_sync_error the
	// failure reason (an empty errText clears it). ErrNotFound when no
	// repository of the organization matches — e.g. one deleted while its
	// sync was running. hostKey/hostPublicKey are the git server key the
	// sync observed on an unpinned repository (backlog 2.41): only a valid
	// pair completes the TOFU pin, anything else is dropped.
	RecordSyncResult(ctx context.Context, orgID, repoID uuid.UUID, at time.Time, errText, hostKey, hostPublicKey string) error
	// HasActiveTemplateJob reports whether a job of the template is not
	// terminal yet — the overlap guard schedules and webhooks ask before
	// enqueuing another run of the same template.
	HasActiveTemplateJob(ctx context.Context, orgID, templateID uuid.UUID) (bool, error)
	// HasActiveRepoSync reports whether a sync_repo job of the repository
	// is not terminal yet — the on_active guard a repo webhook asks.
	HasActiveRepoSync(ctx context.Context, orgID, repoID uuid.UUID) (bool, error)
	// CreateSyncJobOnce creates j, a sync_repo job of repoID, unless a
	// sync of the repository is queued (not yet taken by a worker): then it
	// returns that job and existing true. The check and the insert are
	// atomic against concurrent calls for the same repository.
	CreateSyncJobOnce(ctx context.Context, j Job, payload json.RawMessage, repoID uuid.UUID) (job Job, existing bool, err error)
	// GroupSummaries aggregates the run jobs of each given run group
	// (groups without run jobs are absent from the map).
	GroupSummaries(ctx context.Context, orgID uuid.UUID, groupIDs []uuid.UUID) (map[uuid.UUID]GroupSummary, error)
	// ReserveRunGroup is RunRequest.IdempotencyKey's claim (backlog 2.60):
	// the first call for (orgID, idempotencyKey) reserves candidate as the
	// occurrence's run group and reports reserved true; every later call for
	// the same key reports reserved false and returns that first candidate
	// back, whatever this call's own candidate was. EnqueueRunWith uses
	// reserved to decide whether to actually create jobs or hand back the
	// ones the winning call already created.
	ReserveRunGroup(ctx context.Context, orgID uuid.UUID, idempotencyKey string, candidate uuid.UUID) (groupID uuid.UUID, reserved bool, err error)
	// StartedRunGroup returns the run group an earlier enqueue with this
	// idempotency key claimed and created at least one run job in; nil when
	// the key is unclaimed or its claim created no job.
	StartedRunGroup(ctx context.Context, orgID uuid.UUID, idempotencyKey string) (*uuid.UUID, error)
	// EndKeptOverrides wipes the overrides a failed run kept for its retry
	// and ends their kept time now (backlog 2.55 fix round 2 N2).
	EndKeptOverrides(ctx context.Context, orgID, id uuid.UUID) error
	// EndOrphanedKeptOverrides does the same only when the schedule or
	// trigger the values came from no longer exists, and reports whether
	// it did (fix round 2 N1).
	EndOrphanedKeptOverrides(ctx context.Context, orgID, id uuid.UUID) (bool, error)
}

// Claim is one claimed job ready to ship to a worker, with the binding
// token that pairs it with its RunEvents stream.
type Claim struct {
	Job   workerpb.Job
	Token string
}

// Queue is the claim port the gRPC server calls (through internal/app's
// adapters). It runs outside any request's organization scope, but nothing
// a worker sends is trusted on its own: the gRPC layer accepts only the
// zone the worker's certificate was enrolled for, the claim filters on the
// worker's own organization, the claimed row records the worker
// (SQLQueue.ClaimFor), and the terminal result is accepted only from that
// same worker for a job of its organization and zone
// (SQLQueue.FinishFor); RunEvents is bound by the one-time claim token.
type Queue interface {
	// Claim picks one queued job of orgID for any of the zones, marks it
	// running and returns its payload plus a fresh binding token. A nil
	// claim means the queues behind the zones are empty. orgID is the
	// claiming worker's own organization: a job of any other organization
	// is never returned, whatever zone ids the caller names.
	Claim(ctx context.Context, orgID uuid.UUID, zones []uuid.UUID, version string) (*Claim, error)
	// BindStream validates a claim's binding token and returns the stream
	// the run writes into. ErrUnknownStream for an unknown, expired or
	// already-consumed token.
	BindStream(ctx context.Context, jobID uuid.UUID, token string) (Stream, error)
	// Finish records the terminal status. Idempotent: finishing an already
	// terminal job is a no-op (a worker retrying ReportResult after a
	// failed audit write must not corrupt the record).
	Finish(ctx context.Context, jobID uuid.UUID, status Status, stats map[string]any, errText string) error
}

// CancelRecorder is the optional queue hook Service.Cancel uses to record
// when a cancel was requested, so the reaper can fail a cancelling job
// whose worker never confirmed. The in-process timestamp shares the
// registry's multi-instance limitation, documented at SQLQueue.
type CancelRecorder interface {
	NoteCancelRequested(jobID uuid.UUID, at time.Time)
}

// TemplateRow is the job-template row the enqueue and claim paths need,
// joined with its playbook. The templates service (Task 7) owns the full
// CRUD surface; this task reads the row directly.
type TemplateRow struct {
	ID    uuid.UUID
	Name  string
	OrgID uuid.UUID
	// PlaybookID references the playbooks row; the playbook fields below
	// come from that row in the same lookup.
	PlaybookID     uuid.UUID
	PlaybookRepo   *uuid.UUID
	PlaybookPath   string
	PlaybookInline string
	// Scope is the render.Scope wire format (group_id/host_ids) as stored.
	Scope           json.RawMessage
	Limit           string
	ExtraVars       json.RawMessage
	ExtraVarsSchema json.RawMessage
	CredentialID    *uuid.UUID
	// VaultIdentities is the template's own labelled vault password set
	// (spec decision 1, migration 00059's job_template_vault_credentials —
	// internal/templates' ListVaultCredentials), added to the repository's
	// own set and resolved against it at claim time (VaultResolver, spec
	// decision 2): the template's label wins a collision. Empty for a
	// template whose playbook is not a repo playbook — nothing reads it in
	// that case, there is no repository to decrypt.
	VaultIdentities []VaultIdentity
	// OpenedSecrets are the plaintexts the lookup opened from sealed
	// values in ExtraVars. The claim names every one in its redact list,
	// whatever the schema says about the field it sits under: what was
	// sealed is a secret.
	OpenedSecrets []string
	// AgentEnrollment is the template's Enrol agents switch (migration
	// 00127): a claim of its run with a confirmed list mints only while it
	// is on (enroll_tokens.go).
	AgentEnrollment bool
}

// TemplateSource looks one template up, ErrNotFound when it does not exist
// in the organization.
type TemplateSource interface {
	TemplateLookup(ctx context.Context, orgID, id uuid.UUID) (TemplateRow, error)
}

// ZoneTargets is the set of hosts a job covers in one zone.
type ZoneTargets struct {
	ZoneID  uuid.UUID
	HostIDs []uuid.UUID
}

// ScopeResolver turns a template's scope into the per-zone host lists the
// enqueue path splits jobs along. limit is the run's effective limit
// pattern ("" = none): zones none of whose host names match it get no job,
// while a zone's host list itself is never narrowed by it.
type ScopeResolver interface {
	Resolve(ctx context.Context, orgID uuid.UUID, scope render.Scope, limit string) ([]ZoneTargets, error)
}

// HostLookup is the slice of hosts.Service the host kinds need: every
// target must exist and be managed.
type HostLookup interface {
	GetHost(ctx context.Context, orgID, id uuid.UUID) (hosts.Host, error)
}

// Sealer is the slice of crypto.Box both halves need: the service seals
// host-job payloads, the queue opens them at claim time.
type Sealer interface {
	SealAAD(plain, aad []byte) ([]byte, error)
	OpenAAD(sealed, aad []byte) ([]byte, error)
}

// Service is the org-scoped half of the job queue.
type Service struct {
	store     Store
	queue     Queue
	templates TemplateSource
	resolver  ScopeResolver
	hosts     HostLookup
	zones     DefaultZoneSource
	box       Sealer
	now       func() time.Time
	rand      io.Reader
	// keyGuard is the ChangedHosts source for EnqueueRun's block-on-
	// mismatch. Resolved once at construction from the HostLookup's own
	// type: hosts.Service implements it, unit-test fakes that do not
	// simply leave the guard off.
	keyGuard KeyGuardSource
	// bastionKeyGuard is the ChangedBastions source for the jump hosts'
	// block-on-mismatch (backlog 2.40), resolved the same way from the
	// host lookup's type; unwired, the bastion refusal is simply off.
	bastionKeyGuard BastionKeyGuardSource
	// fullPins is the PinnedPublicKeys source for the org pin requirement
	// (backlog 2.44), resolved from the HostLookup's own type like
	// keyGuard. Unwired, the refusal is simply off.
	fullPins FullPinSource
	// settings is the org-level job settings store (backlog 2.44),
	// resolved from the Store's own type; a store that does not carry the
	// capability keeps the refusal off and the settings routes failing
	// closed.
	settings jobSettingsStore
	// rotationTargets is the credential-referencing store the rotation
	// enqueue needs, resolved from the queue's own type (SQLQueue
	// implements it with org-scoped reads); a queue that does not leaves
	// rotation enqueueing fail-closed.
	rotationTargets RotationTargets
	// broker is the run events' in-process SSE fan-out, created here and
	// handed to the queue after construction (SetEventBroker) so the
	// append path feeds it. Subscribe is the only reader.
	broker *Broker
	// followUps plans a run's follow-ups at enqueue time (SetFollowUpPlanner);
	// unwired, nothing is planned.
	followUps FollowUpPlanner
	// templateExists is the optional cheap existence check, resolved from
	// the TemplateSource's own type.
	templateExists TemplateExistence
}

// NewService wires the store, the claim queue, the template source, the
// scope resolver, the host lookup, the default-zone source, the sealing
// box, the clock and the entropy source for run-group ids. When the host
// lookup implements KeyGuardSource — hosts.Service always does — EnqueueRun
// blocks on changed host keys.
func NewService(store Store, queue Queue, templates TemplateSource, resolver ScopeResolver, hosts HostLookup, zones DefaultZoneSource, box Sealer, now func() time.Time, rand io.Reader) *Service {
	s := &Service{store: store, queue: queue, templates: templates, resolver: resolver, hosts: hosts, zones: zones, box: box, now: now, rand: rand}
	if te, ok := templates.(TemplateExistence); ok {
		s.templateExists = te
	}
	if g, ok := hosts.(KeyGuardSource); ok {
		s.keyGuard = g
	}
	if bg, ok := hosts.(BastionKeyGuardSource); ok {
		s.bastionKeyGuard = bg
	}
	if fp, ok := hosts.(FullPinSource); ok {
		s.fullPins = fp
	}
	if st, ok := store.(jobSettingsStore); ok {
		s.settings = st
	}
	if rt, ok := queue.(RotationTargets); ok {
		s.rotationTargets = rt
	}
	s.broker = NewBroker()
	return s
}

// KeyGuardSource is the slice of hosts.Service EnqueueRun's block-on-
// mismatch needs: which of the given hosts' LATEST connection test reports
// a changed host key. Declared here, next to its consumer, so unit tests
// can drive fakes and internal/app wires the real hosts service.
type KeyGuardSource interface {
	ChangedHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]bool, error)
}

// scopeJSON is the render.Scope wire format as stored in
// job_templates.scope (plan: group_id/host_ids/null).
type scopeJSON struct {
	GroupID *uuid.UUID  `json:"group_id"`
	HostIDs []uuid.UUID `json:"host_ids"`
}

func parseScope(raw json.RawMessage) (render.Scope, error) {
	var sj scopeJSON
	if err := json.Unmarshal(raw, &sj); err != nil {
		return render.Scope{}, fmt.Errorf("%w: scope is not a valid scope document", ErrInvalidInput)
	}
	return render.Scope{GroupID: sj.GroupID, HostIDs: sj.HostIDs}, nil
}

// EnqueueRun validates the template, resolves its scope into per-zone host
// lists and inserts one job per involved zone, all sharing a run group.
// The snapshot is NOT rendered here: it is rendered at claim time, so the
// worker runs against the inventory as it looks when the run starts, and
// nothing secret is ever stored on the job row.
func (s *Service) EnqueueRun(ctx context.Context, orgID, templateID uuid.UUID, actor *uuid.UUID) ([]Job, error) {
	return s.EnqueueRunWith(ctx, orgID, templateID, RunRequest{Trigger: TriggerManual, Actor: actor})
}

// newID generates a UUIDv7 from the injected entropy source. An entropy
// failure is fatal, matching uuid.Must's contract everywhere else in the
// codebase.
func (s *Service) newID() uuid.UUID {
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return id
}

// enqueueRunScope is the zone-splitting core EnqueueRunWith and RetryFailed
// share. limit is the run's effective limit pattern ("" = none): the scope
// resolution gates zones on it — a zone the limit matches no host of gets
// no job, a run left with zero jobs overall fails with ErrEmptyScope —
// while each surviving zone's job keeps the zone's full host list. group is
// every created job's run_group_id: EnqueueRunWith passes its own fresh id
// for an unkeyed request, or the id ReserveRunGroup already claimed for a
// keyed one — this function never generates its own.
//
// alreadyDone is non-nil only for a keyed request whose key was already
// claimed by an earlier call (EnqueueRunWith): the jobs that earlier call
// itself created, by zone. A zone alreadyDone already covers gets no second
// job — the ordinary retry this key exists to catch (an earlier call that
// enqueued every zone, then whatever should have recorded that succeeding
// failed) ends up creating nothing at all here, returning alreadyDone as-is.
// A zone it does NOT cover still gets one: the earlier call may have been
// interrupted partway through a multi-zone enqueue (a manager shutdown
// mid-loop), and treating "some jobs already exist" as "this occurrence is
// fully handled" would silently leave its other zones un-enqueued forever.
// When alreadyDone is non-empty and the scope now fails to resolve at all
// (ErrEmptyScope, ErrHostKeyChanged, ErrAllHostsExcluded, an unpinned-host
// refusal — the live inventory can simply have changed between attempts),
// alreadyDone is returned instead of propagating that failure: the
// occurrence already has a result, and this is still a replay of it.
// enqueueRunScope creates one job per zone. On a failure partway it
// returns the jobs it DID create alongside the error: they exist and
// will run, so a caller that treats the error as "nothing happened"
// records a falsehood (backlog 2.60). A retry with the same
// IdempotencyKey fills in the zones this call never reached.
func (s *Service) enqueueRunScope(ctx context.Context, orgID, templateID uuid.UUID, scope render.Scope, limit string, req RunRequest, group uuid.UUID, alreadyDone []Job) ([]Job, error) {
	targets, excluded, err := s.resolveRunTargets(ctx, orgID, scope, limit, req)
	if err != nil {
		if len(alreadyDone) > 0 {
			return alreadyDone, nil
		}
		return nil, err
	}

	if req.RefuseCoveredZoneGrowth && len(alreadyDone) > 0 {
		if err := refuseCoveredZoneGrowth(targets, alreadyDone); err != nil {
			return nil, err
		}
	}
	done := make(map[uuid.UUID]bool, len(alreadyDone))
	for _, j := range alreadyDone {
		done[j.ZoneID] = true
	}

	now := s.now()
	tmplID := templateID
	out := append([]Job{}, alreadyDone...) //nolint:gocritic // alreadyDone is this call's own slice, never reused by its caller
	for _, t := range targets {
		if done[t.ZoneID] {
			continue
		}
		j := Job{
			ID: s.newID(), OrgID: orgID, ZoneID: t.ZoneID,
			Kind: KindRun, TemplateID: &tmplID, HostIDs: t.HostIDs,
			Status: StatusQueued, RunGroupID: group, Trigger: req.Trigger,
			TriggerRef: req.TriggerRef, ActorID: req.Actor, CreatedAt: now,
			HostsExcluded: excluded, CheckMode: req.Overrides.check(), DryRun: req.Overrides.dryRun(), PinnedCommit: req.PinnedCommit,
			PinnedRepoID: pinnedRepo(req.PinnedCommit, req.pinnedRepo), EnrollHostIDs: req.EnrollHostIDs,
		}
		// Kept values always name their schedule or trigger (fix round 2
		// N4, jobs_kept_overrides_source_check): without one nothing is
		// kept.
		if source := cmp.Or(req.Overrides.keptFrom(), req.TriggerRef); req.keepOverrides && source != nil {
			j.KeepOverrides, j.OverridesKeptCap, j.OverridesSourceRef = true, req.Overrides.KeptUntil, source
		}
		payload, err := s.runPayload(j, req.Overrides)
		if err != nil {
			return out, err
		}
		if err := s.store.CreateJob(ctx, j, payload); err != nil {
			// WITH what has been created so far, not instead of it
			// (backlog 2.60). The jobs for the zones already past
			// exist and will run; discarding them from the answer told
			// the caller nothing happened, so a schedule recorded the
			// occurrence FAILED while part of it was running, and the
			// run that did start was linked to nothing.
			return out, err
		}
		out = append(out, j)
	}
	return out, nil
}

// resolveRunTargets resolves the scope and applies every guard
// enqueueRunScope itself used to apply inline, in order: the scope itself
// (ErrEmptyScope), the narrowing to req.OnlyHost (ErrHostNotInScope, also
// for a scope that selects nothing), the changed-host-key block (spec §5,
// ErrHostKeyChanged), the maintenance exclusion (ErrAllHostsExcluded —
// after the key-changed guard, so a key change and an exclusion together
// emptying the scope still reports ErrAllHostsExcluded even though some
// dropped hosts were actually excluded for a changed key, not
// maintenance), and the unpinned-hosts refusal (backlog 2.44).
func (s *Service) resolveRunTargets(ctx context.Context, orgID uuid.UUID, scope render.Scope, limit string, req RunRequest) ([]ZoneTargets, int, error) {
	targets, err := s.scopeTargets(ctx, orgID, scope, limit, req)
	if err != nil {
		return nil, 0, err
	}
	if s.keyGuard != nil {
		targets, err = s.excludeKeyChanged(ctx, orgID, targets)
		if err != nil {
			return nil, 0, err
		}
		if len(targets) == 0 {
			return nil, 0, ErrHostKeyChanged
		}
	}
	// How many the exclusion actually dropped, counted over the
	// deduplicated host set before and after — the run's own numbers
	// describe only what remained, so this is the only record that the
	// others existed (backlog 2.81). Hosts a CHANGED KEY removed are
	// deliberately not in it: they are a different refusal, with its
	// own error and its own place in the run view.
	excluded := 0
	if len(req.ExcludeHosts) > 0 {
		before := len(zoneTargetIDs(targets))
		if targets = excludeHosts(targets, req.ExcludeHosts); len(targets) == 0 {
			return nil, 0, ErrAllHostsExcluded
		}
		excluded = before - len(zoneTargetIDs(targets))
	}
	if err := s.refuseUnpinnedHosts(ctx, orgID, zoneTargetIDs(targets)); err != nil {
		return nil, 0, err
	}
	return targets, excluded, nil
}

// scopeTargets is resolveRunTargets' first two guards, which CheckRunScope
// shares: the scope under limit (ErrEmptyScope) and the narrowing to
// req.OnlyHost or req.OnlyHosts (ErrHostNotInScope, also for a scope that
// selects nothing).
func (s *Service) scopeTargets(ctx context.Context, orgID uuid.UUID, scope render.Scope, limit string, req RunRequest) ([]ZoneTargets, error) {
	targets, err := s.resolver.Resolve(ctx, orgID, scope, limit)
	if err == nil && len(targets) == 0 {
		err = ErrEmptyScope
	}
	if err != nil {
		if (req.OnlyHost != nil || len(req.OnlyHosts) > 0) && errors.Is(err, ErrEmptyScope) {
			// A scope that selects nothing does not select the one host either.
			return nil, ErrHostNotInScope
		}
		return nil, err
	}
	if req.OnlyHost != nil {
		if targets = onlyHost(targets, *req.OnlyHost); len(targets) == 0 {
			return nil, ErrHostNotInScope
		}
	}
	if len(req.OnlyHosts) > 0 {
		if targets = onlyHosts(targets, req.OnlyHosts); len(targets) == 0 {
			return nil, ErrHostNotInScope
		}
	}
	return targets, nil
}

// onlyHost keeps just the given host of the per-zone targets: at most one
// zone holding that one host, none when the scope does not select it.
func onlyHost(targets []ZoneTargets, id uuid.UUID) []ZoneTargets {
	for _, t := range targets {
		if slices.Contains(t.HostIDs, id) {
			return []ZoneTargets{{ZoneID: t.ZoneID, HostIDs: []uuid.UUID{id}}}
		}
	}
	return nil
}

// onlyHosts keeps just the given hosts of the per-zone targets; a zone left
// without hosts is dropped.
func onlyHosts(targets []ZoneTargets, keep []uuid.UUID) []ZoneTargets {
	out := make([]ZoneTargets, 0, len(targets))
	for _, t := range targets {
		var kept []uuid.UUID
		for _, id := range t.HostIDs {
			if slices.Contains(keep, id) {
				kept = append(kept, id)
			}
		}
		if len(kept) > 0 {
			out = append(out, ZoneTargets{ZoneID: t.ZoneID, HostIDs: kept})
		}
	}
	return out
}

// zoneTargetIDs collects the deduplicated host ids across the per-zone
// targets, the guard checks' input.
func zoneTargetIDs(targets []ZoneTargets) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(targets))
	seen := map[uuid.UUID]bool{}
	for _, t := range targets {
		for _, id := range t.HostIDs {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// excludeKeyChanged drops every targeted host whose latest connection test
// reports a changed host key from the per-zone targets. A guard failure
// fails the enqueue closed.
func (s *Service) excludeKeyChanged(ctx context.Context, orgID uuid.UUID, targets []ZoneTargets) ([]ZoneTargets, error) {
	ids := zoneTargetIDs(targets)
	if len(ids) == 0 {
		return targets, nil
	}
	changed, err := s.keyGuard.ChangedHosts(ctx, orgID, ids)
	if err != nil {
		return nil, fmt.Errorf("resolve changed host keys: %w", err)
	}
	if len(changed) == 0 {
		return targets, nil
	}
	out := make([]ZoneTargets, 0, len(targets))
	for _, t := range targets {
		kept := t.HostIDs[:0:0]
		for _, id := range t.HostIDs {
			if !changed[id] {
				kept = append(kept, id)
			}
		}
		if len(kept) > 0 {
			out = append(out, ZoneTargets{ZoneID: t.ZoneID, HostIDs: kept})
		}
	}
	return out, nil
}

// EnqueueHostJob enqueues connection_test / bootstrap / rotate_key / adhoc
// / sync_repo jobs for explicit hosts: one job per zone the hosts live in,
// all sharing a run group. The payload is sealed with the box (AAD
// job:<orgID>:<jobID>) before insert, because bootstrap and rotate_key
// carry secrets. The returned Job is the first of the group; callers that
// need every job of the group list by RunGroupID. trigger names what put
// the job in the queue — manual for operator actions, system for the
// background scheduler.
func (s *Service) EnqueueHostJob(ctx context.Context, orgID uuid.UUID, kind Kind, hostIDs []uuid.UUID, payload json.RawMessage, trigger string, actor *uuid.UUID) (Job, error) {
	if !kind.IsHostKind() || kind == KindRevokeKey {
		return Job{}, fmt.Errorf("%w: kind must be one of adhoc, connection_test, bootstrap, rotate_key, sync_repo (run goes through EnqueueRun; revoke_key only through a rotation's finalize)", ErrInvalidInput)
	}
	if len(hostIDs) == 0 {
		return Job{}, fmt.Errorf("%w: at least one host is required", ErrInvalidInput)
	}
	if trigger == "" {
		trigger = TriggerManual
	}
	// Validate every host first, so a bad id fails the whole enqueue
	// before any job row exists. The kinds that run playbooks over SSH
	// (bootstrap, rotate_key; ad-hoc through EnqueueAdhoc) refuse a host
	// whose key changed; the connection test is how a key gets re-verified
	// and is never refused.
	byZone := map[uuid.UUID][]uuid.UUID{}
	var zoneOrder []uuid.UUID
	for _, id := range hostIDs {
		h, err := s.hosts.GetHost(ctx, orgID, id)
		if err != nil {
			// A host from another org must be as invisible as one that
			// does not exist: map hosts' own sentinel onto this package's.
			if errors.Is(err, hosts.ErrNotFound) {
				err = ErrNotFound
			}
			return Job{}, fmt.Errorf("host %s: %w", id, err)
		}
		if !h.Managed {
			return Job{}, fmt.Errorf("%w: host %s is not managed", ErrInvalidInput, id)
		}
		if _, ok := byZone[h.ZoneID]; !ok {
			zoneOrder = append(zoneOrder, h.ZoneID)
		}
		if !slices.Contains(byZone[h.ZoneID], id) {
			byZone[h.ZoneID] = append(byZone[h.ZoneID], id)
		}
	}
	if kind == KindBootstrap || kind == KindRotateKey || kind == KindAdhoc {
		if err := s.refuseChangedHosts(ctx, orgID, hostIDs); err != nil {
			return Job{}, err
		}
		// The pin requirement (backlog 2.44) guards the same SSH-driving
		// kinds; the connection test is how a host gets pinned and stays
		// refused by neither.
		if err := s.refuseUnpinnedHosts(ctx, orgID, hostIDs); err != nil {
			return Job{}, err
		}
	}
	created, err := s.insertHostJobs(ctx, orgID, kind, byZone, zoneOrder, payload, trigger, actor)
	if err != nil {
		return Job{}, err
	}
	return created[0], nil
}

// refuseChangedHosts fails with ErrHostKeyChanged, naming the first affected
// host, when any of the explicitly targeted hosts has a changed key. A
// service built without the guard (unit-test fakes) refuses nothing; a
// guard failure fails the enqueue closed.
func (s *Service) refuseChangedHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) error {
	if s.keyGuard == nil || len(hostIDs) == 0 {
		return nil
	}
	changed, err := s.keyGuard.ChangedHosts(ctx, orgID, hostIDs)
	if err != nil {
		return fmt.Errorf("resolve changed host keys: %w", err)
	}
	for _, id := range hostIDs {
		if changed[id] {
			return fmt.Errorf("%w: host %s", ErrHostKeyChanged, id)
		}
	}
	return nil
}

// insertHostJobs is the per-zone insert core EnqueueHostJob and
// EnqueueAdhoc share: one job per zone in zoneOrder's order, all sharing a
// fresh run group, the kind payload (when any) sealed with the box under
// the job's own AAD before insert. Callers have already validated their
// targets; zoneOrder is never empty for a validated enqueue.
func (s *Service) insertHostJobs(ctx context.Context, orgID uuid.UUID, kind Kind, byZone map[uuid.UUID][]uuid.UUID, zoneOrder []uuid.UUID, payload json.RawMessage, trigger string, actor *uuid.UUID) ([]Job, error) {
	group := s.newID()
	now := s.now()
	created := make([]Job, 0, len(zoneOrder))
	for _, zoneID := range zoneOrder {
		j := Job{
			ID: s.newID(), OrgID: orgID, ZoneID: zoneID,
			Kind: kind, HostIDs: byZone[zoneID],
			Status: StatusQueued, RunGroupID: group, Trigger: trigger,
			ActorID: actor, CreatedAt: now,
		}
		stored := json.RawMessage(nil)
		if len(payload) > 0 {
			sealed, err := s.sealPayload(j, payload)
			if err != nil {
				return nil, err
			}
			stored = sealed
		}
		if err := s.store.CreateJob(ctx, j, stored); err != nil {
			return nil, err
		}
		created = append(created, j)
	}
	return created, nil
}

// sealPayload seals the kind-specific JSON and returns the stored jsonb
// form: a JSON string carrying the base64 ciphertext.
func (s *Service) sealPayload(j Job, payload json.RawMessage) (json.RawMessage, error) {
	sealed, err := s.box.SealAAD(payload, JobAAD(j.OrgID, j.ID))
	if err != nil {
		return nil, fmt.Errorf("seal job payload: %w", err)
	}
	enc := base64.StdEncoding.EncodeToString(sealed)
	return json.RawMessage(`"` + enc + `"`), nil
}

// syncPayload is a sync_repo job's kind payload: the one reference the
// worker needs. It carries no secret, so it is stored plain — never sealed.
type syncPayload struct {
	RepoID uuid.UUID `json:"repo_id"`
	// SyncedRef is what the claim sent the worker to fetch (SyncedRef),
	// written onto the stored payload at the claim and handed to the
	// source sink at the finish; empty for a sync claimed by an older
	// manager.
	SyncedRef string `json:"synced_ref,omitempty"`
}

// syncResultPayload is the manager-side mirror of the worker's sync result
// event (backlog 2.41): the ok event the sync executor sends carries the
// requirements outcome and — on an unpinned repository whose fetch spoke
// ssh — the git server key it observed (fingerprint plus full key) for the
// TOFU pin. Both fields are empty when the repository was already pinned
// (the worker verified the pin itself) or fetched over https.
type syncResultPayload struct {
	HostKey       string `json:"host_key"`
	HostPublicKey string `json:"host_public_key"`
}

// EnqueueSync enqueues one sync_repo job for the repository, unless a sync
// of it is queued: then it returns that job and alreadyRunning true (spec
// 2026-11-25 G), so asking twice never queues twice. A sync a worker has
// already taken may have fetched before what the caller wants to see, so
// it does not count: a new one is queued behind it. sync_repo
// is deliberately NOT host-bound: it runs once, in the organization's
// default zone (resolved through the DefaultZoneSource port), so the git
// fetch happens regardless of how many hosts the org manages and without
// rendering any inventory snapshot. The payload is plain JSON — nothing in
// it is secret — so the claim path passes it through unsealed.
func (s *Service) EnqueueSync(ctx context.Context, orgID, repoID uuid.UUID, actor *uuid.UUID) (job Job, alreadyRunning bool, err error) {
	j, payload, err := s.syncJob(ctx, orgID, repoID, RunRequest{Trigger: TriggerManual, Actor: actor})
	if err != nil {
		return Job{}, false, err
	}
	return s.store.CreateSyncJobOnce(ctx, j, payload, repoID)
}

// enqueueSync enqueues a sync_repo job whatever else runs (EnqueueSyncWith:
// a repo_sync webhook has its own on_active rule).
func (s *Service) enqueueSync(ctx context.Context, orgID, repoID uuid.UUID, req RunRequest) (Job, error) {
	j, payload, err := s.syncJob(ctx, orgID, repoID, req)
	if err != nil {
		return Job{}, err
	}
	if err := s.store.CreateJob(ctx, j, payload); err != nil {
		return Job{}, err
	}
	return j, nil
}

// syncJob is a new sync_repo job of the repository and its payload.
func (s *Service) syncJob(ctx context.Context, orgID, repoID uuid.UUID, req RunRequest) (Job, json.RawMessage, error) {
	zoneID, err := s.defaultZone(ctx, orgID)
	if err != nil {
		return Job{}, nil, err
	}
	payload, err := json.Marshal(syncPayload{RepoID: repoID})
	if err != nil {
		return Job{}, nil, fmt.Errorf("encode sync payload: %w", err)
	}
	group := req.RunGroupID
	if group == uuid.Nil {
		group = s.newID()
	}
	j := Job{
		ID: s.newID(), OrgID: orgID, ZoneID: zoneID,
		Kind: KindSyncRepo, HostIDs: []uuid.UUID{},
		Status: StatusQueued, RunGroupID: group, Trigger: req.Trigger,
		TriggerRef: req.TriggerRef, ActorID: req.Actor, CreatedAt: s.now(),
	}
	return j, payload, nil
}

// defaultZone resolves the organization's "default" zone; ErrNoZone when it
// is genuinely absent (a startup-reconciliation failure an operator must
// heal — see ErrNoZone).
func (s *Service) defaultZone(ctx context.Context, orgID uuid.UUID) (uuid.UUID, error) {
	if s.zones == nil {
		return uuid.Nil, fmt.Errorf("%w: no zone source wired", ErrNoZone)
	}
	zones, err := s.zones.ListZones(ctx, orgID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("list zones: %w", err)
	}
	for _, z := range zones {
		if z.Slug == hosts.DefaultZoneSlug {
			return z.ID, nil
		}
	}
	return uuid.Nil, fmt.Errorf("%w: sync_repo jobs run in the default zone", ErrNoZone)
}

// RecordSyncResult stamps a sync_repo job's terminal outcome onto its
// repository row (last_sync / last_sync_error), so the repository list can
// show when the org's playbook sources last fetched — and, backlog 2.41,
// completes the repository's git server key pin from what the worker
// observed. The sync sink wiring (SQLQueue.SetSyncSink) calls this on the
// finish path; it is exposed as a service method because the repository
// row is org-scoped data.
//
// hostKey/hostPublicKey are the git server key the sync observed on an
// unpinned repository: the fingerprint and the full key in authorized-key
// form. Only a valid pair — one key line whose fingerprint is hostKey —
// completes the TOFU pin; a malformed or half-paired report is dropped
// rather than stored, the same keep-what-can-be-trusted rule
// RecordConnectionTest applies. The sync result itself is recorded either
// way: the pin is a security artifact, not the sync's outcome.
func (s *Service) RecordSyncResult(ctx context.Context, orgID, repoID uuid.UUID, at time.Time, errText, hostKey, hostPublicKey string) error {
	if hostKey != "" && hostPublicKey != "" && checkRepoHostKey(hostKey, hostPublicKey) != nil {
		hostKey, hostPublicKey = "", ""
	}
	if hostKey == "" || hostPublicKey == "" {
		hostKey, hostPublicKey = "", ""
	}
	return s.store.RecordSyncResult(ctx, orgID, repoID, at, errText, hostKey, hostPublicKey)
}

// payloadCleaner is the optional queue hook Service.Cancel uses to drop a
// cancelled-before-claim job's sealed payload — the same at-rest lifetime
// rule SQLQueue.Finish applies to terminal jobs: a queued bootstrap or
// rotate_key job that never shipped carries its one-time login or pending
// key for nothing.
type payloadCleaner interface {
	ClearTerminalPayload(ctx context.Context, jobID uuid.UUID)
}

// Cancel asks a job to stop. A queued job has never been shipped, so it is
// cancelled outright; a claimed/running job enters cancelling and the
// worker confirms through its terminal ReportResult. The cancel-request
// timestamp is recorded on the queue (when it implements CancelRecorder)
// for the reaper's confirmation deadline. A job cancelled before its claim
// has its sealed payload wiped immediately (when the queue implements
// payloadCleaner): it will never run, so its secrets must not linger.
func (s *Service) Cancel(ctx context.Context, orgID, id uuid.UUID) error {
	if _, err := s.store.GetJob(ctx, orgID, id); err != nil {
		return err
	}
	status, err := s.store.CancelJob(ctx, orgID, id)
	if err != nil {
		return err
	}
	if status == StatusCancelling {
		if cr, ok := s.queue.(CancelRecorder); ok {
			cr.NoteCancelRequested(id, s.now())
		}
	}
	// Only a job the cancel made terminal loses its payload here: a running
	// job in cancelling may still finish (a rotation or a test the worker
	// completes before it sees the directive), and its own terminal
	// transition wipes the payload when it ends.
	if status == StatusCancelled {
		if cp, ok := s.queue.(payloadCleaner); ok {
			cp.ClearTerminalPayload(ctx, id)
		}
	}
	return nil
}

// RetryFailed re-runs only the hosts a finished run failed on: it collects
// the failed and unreachable host ids from the finished job's stats,
// narrows the template's scope to them and enqueues a new run group. Only
// terminal failed/error run jobs can be retried.
func (s *Service) RetryFailed(ctx context.Context, orgID, id uuid.UUID, actor *uuid.UUID) ([]Job, error) {
	return s.RetryFailedWith(ctx, orgID, id, actor, nil, nil)
}

// RetryFailedWith is RetryFailed carrying overrides and the hosts its
// person confirmed it enrols agents on: the retry of a run an approved run
// request started repeats that request's extra vars (spec 2026-11-25 A,
// final review M1), which the run request service hands over already
// checked (runrequests.Service.RetryOverrides); enroll is the list a
// person confirmed for a retry of a template with agent enrollment
// (agentenroll.Service.ConfirmRetry; spec 2026-11-25 B), nil for none.
func (s *Service) RetryFailedWith(ctx context.Context, orgID, id uuid.UUID, actor *uuid.UUID, overrides *RunOverrides, enroll []uuid.UUID) ([]Job, error) {
	return s.RetryFailedInto(ctx, orgID, id, actor, "", s.newID(), nil, ApprovedRun{EnrollHostIDs: enroll}, overrides)
}

// RetryFailedInto is RetryFailed with the run group the retry's jobs join:
// an approved run request passes its own id (spec 2026-11-16 assistant
// access), so a claim of the retry finds the request. followUps narrows the
// follow-ups copied from the original run: nil copies all, a list only
// those templates, an empty one none. idempotencyKey is
// RunRequest.IdempotencyKey for a retry: an approved retry request passes
// the key its run approval would (backlog 2.120), so approving it again
// after a failed enqueue replays the jobs the first attempt created instead
// of retrying twice. Empty (the retry route) reserves nothing.
//
// approved is what an approved retry request stored (spec 2026-11-25 A,
// B); the zero value for a person's retry. A retry runs the commit its
// original job ran: the original's pin wins; approved.PinnedCommit pins a
// retry of an unpinned job (an approved retry request passes the commit
// its picture showed), and "" leaves it on the branch tip as before. Its
// jobs store approved.EnrollHostIDs. overrides, when not nil, are the
// retry's own (an approved run request's extra vars it repeats). With
// Check the retry is a dry run of the failed hosts (backlog 2.150): it
// meets a manual dry run's rules (checkRunRequest) and copies no
// follow-ups, since a dry run starts none.
func (s *Service) RetryFailedInto(ctx context.Context, orgID, id uuid.UUID, actor *uuid.UUID, idempotencyKey string, group uuid.UUID, followUps *[]uuid.UUID, approved ApprovedRun, overrides *RunOverrides) ([]Job, error) {
	if err := checkRunRequest(RunRequest{Trigger: TriggerManual, Overrides: overrides}); err != nil {
		return nil, err
	}
	j, retry, err := s.retryTarget(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	group, alreadyDone, err := s.reserveRunGroup(ctx, orgID, idempotencyKey, group)
	if err != nil {
		return nil, err
	}
	tmpl, err := s.templates.TemplateLookup(ctx, orgID, *j.TemplateID)
	if err != nil {
		return nil, err
	}
	if s.followUps != nil && !overrides.check() {
		if err := s.followUps.CopyFollowUps(ctx, orgID, j.RunGroupID, group, actor, followUps); err != nil {
			return nil, fmt.Errorf("copy follow-ups: %w", err)
		}
	}
	// Only an approved retry request keys a retry: its re-approval refuses
	// a covered zone that grew (backlog 2.142).
	req := RunRequest{Trigger: TriggerManual, Actor: actor, PinnedCommit: cmp.Or(j.PinnedCommit, approved.PinnedCommit), Overrides: overrides,
		EnrollHostIDs: approved.EnrollHostIDs, RefuseCoveredZoneGrowth: idempotencyKey != "", keepOverrides: keepsOverrides(tmpl, overrides)}
	if err := checkPin(tmpl, req); err != nil {
		return nil, err
	}
	if err := checkRetryPinRepo(j, tmpl); err != nil {
		return nil, err
	}
	req.pinnedRepo = tmpl.PlaybookRepo
	// A retry repeating a run's kept limit gates on it: it replaced the
	// template's in that run, so the failed hosts lie inside it (backlog
	// 2.55); every other retry gates on the template's own limit.
	return s.enqueueRunScope(ctx, orgID, tmpl.ID, render.Scope{HostIDs: retry}, effectiveLimit(tmpl.Limit, overrides), req, group, alreadyDone)
}

// RetryTargets is RetryFailed's checks without the enqueue: the template
// and the host ids a retry of the finished run id would target. A run
// request for a retry is validated with it (spec 2026-11-16 assistant
// access). It also returns the finished job's own run group, whose
// follow-ups a retry copies.
func (s *Service) RetryTargets(ctx context.Context, orgID, id uuid.UUID) (templateID, runGroupID uuid.UUID, hosts []uuid.UUID, err error) {
	j, retry, err := s.retryTarget(ctx, orgID, id)
	if err != nil {
		return uuid.Nil, uuid.Nil, nil, err
	}
	return *j.TemplateID, j.RunGroupID, retry, nil
}

// retryTarget is RetryTargets returning the finished job itself, whose run
// group a retry copies the follow-ups from (spec 2026-11-16 job chaining).
func (s *Service) retryTarget(ctx context.Context, orgID, id uuid.UUID) (Job, []uuid.UUID, error) {
	j, err := s.store.GetJob(ctx, orgID, id)
	if err != nil {
		return Job{}, nil, err
	}
	if j.Kind != KindRun {
		return Job{}, nil, fmt.Errorf("%w: only run jobs can be retried", ErrInvalidInput)
	}
	if j.CheckMode {
		// A retry is a real run of the failed hosts: a dry run's failures
		// are no reason to change them (spec 2026-11-22 §1).
		return Job{}, nil, ErrDryRunNotRetryable
	}
	if !j.Status.Terminal() {
		return Job{}, nil, fmt.Errorf("%w: job has not finished yet", ErrNotRunning)
	}
	if j.Status != StatusFailed && j.Status != StatusError {
		return Job{}, nil, fmt.Errorf("%w: only failed or errored runs can be retried", ErrNothingToRetry)
	}
	if j.TemplateID == nil {
		return Job{}, nil, fmt.Errorf("%w: job carries no template", ErrInvalidInput)
	}
	retry := failedHostIDs(j.Stats, j.HostIDs)
	if len(retry) == 0 {
		return Job{}, nil, ErrNothingToRetry
	}
	return j, retry, nil
}

// failedHostIDs intersects the stats' failed/unreachable host ids with the
// job's own targets, so a worker reporting stale ids can never widen a
// retry beyond the original scope.
func failedHostIDs(stats map[string]any, targets []uuid.UUID) []uuid.UUID {
	want := make(map[uuid.UUID]bool, len(targets))
	for _, id := range targets {
		want[id] = true
	}
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, key := range []string{StatsFailedHosts, StatsUnreachableHosts} {
		raw, ok := stats[key]
		if !ok {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			continue
		}
		for _, v := range list {
			s, ok := v.(string)
			if !ok {
				continue
			}
			id, err := uuid.Parse(s)
			if err != nil || !want[id] || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Get returns one job, ErrNotFound when it does not exist in the org.
func (s *Service) Get(ctx context.Context, orgID, id uuid.UUID) (Job, error) {
	return s.store.GetJob(ctx, orgID, id)
}

// List returns a keyset-paginated page of the org's jobs, newest first.
func (s *Service) List(ctx context.Context, orgID uuid.UUID, f Filter, cursor string, limit int) ([]Job, string, error) {
	return s.store.ListJobs(ctx, orgID, f, cursor, clampLimit(limit))
}

// Sort keys of ListPage; the default is SortCreated, newest first. Status
// orders by lifecycle rank: queued, claimed, running, cancelling, succeeded,
// failed, cancelled, error.
const (
	SortCreated = "created"
	SortStatus  = "status"
	SortKind    = "kind"
	SortTrigger = "trigger"
)

// ListPage returns one offset page of the org's jobs matching f and the total
// number of matches (see Store.ListJobsPage).
func (s *Service) ListPage(ctx context.Context, orgID uuid.UUID, f Filter, p paging.Page) ([]Job, int, error) {
	return s.store.ListJobsPage(ctx, orgID, f, p)
}

// Events returns the job's events matching f, ordered by seq, at most
// f.Limit (MaxEventLimit when unset); ErrInvalidInput for a limit or state
// outside the contract. The job is resolved first, so a job id from another
// organization is exactly as invisible as one that does not exist — and
// the event read below is filtered by the resolved org, never by the
// caller's claim. The job's creation time (less EventClockSlack) bounds
// the read so it touches only the job's own chunks.
func (s *Service) Events(ctx context.Context, orgID, id uuid.UUID, f EventFilter) ([]Event, error) {
	f, err := f.normalize()
	if err != nil {
		return nil, err
	}
	j, err := s.store.GetJob(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	return s.store.ListJobEvents(ctx, orgID, id, j.CreatedAt.Add(-EventClockSlack), f)
}
