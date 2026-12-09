package jobs

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/ansiblevars"
	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/pb/workerpb"
	"github.com/noixdev/pulsix/internal/sshconf"
	"github.com/noixdev/pulsix/internal/worker/sshprobe"
)

// SQLQueue is the claim half of the job queue and the ONE org-unscoped
// store in the system (plan Global Constraints): the claim path is not bound
// to a request's organization, so the claim, the event append, the finish
// and the reaper run on the raw pool (db.Pool()) with explicit ids and no
// row-level-security scope — the claim filters on the claiming worker's
// own organization explicitly (see Claim). The org-scoped reads the payload build needs —
// inventory, credentials, bastions, the template row — run through q.db
// inside a db.WithOrgScope bound to the claimed job's organization, so RLS
// still applies to them.
//
// worker_id records the claiming worker on ClaimFor (the gRPC path) and is
// what binds the terminal result to that worker (FinishFor); the manager's
// own unbound Claim leaves it NULL, and such a job accepts no worker's
// result.
//
// streams, the bound-stream registry, is in-process and is the source of
// truth for "a worker is still attached" — the reaper requeues stale
// claims against it. Multi-instance managers are v0.6; until then a
// restart unbinds every stream, exactly like the gRPC token registry it
// mirrors, and a cancelling job's deadline falls back to claimed_at.
type SQLQueue struct {
	db        *db.DB
	box       Sealer
	renderer  SnapshotSource
	creds     CredentialSource
	templates TemplateSource
	bastions  BastionSource
	// repos resolves the repository a repo playbook's claim fetches. Nil
	// until SetRepoSource is called after construction — the same
	// circularity the sync sink has: the concrete source is the
	// repos.Service, which itself is built with the jobs service this
	// queue belongs to.
	repos RepoSource
	// vaultResolver merges a repo playbook's repository and template vault
	// identities (SetVaultResolver): repos.ResolveVaultIdentities, reached
	// through the port because this package cannot import internal/repos
	// (see VaultResolver's own comment). Nil fails a repo playbook's claim
	// closed only once it actually names a vault identity on either side —
	// see repoKindPayload.
	vaultResolver VaultResolver
	// pins is the optional source of host-key fingerprints (the hosts
	// service). Nil until SetKeyPins: a connection_test claim without it
	// fails closed — the probe could not run trust on first use against
	// the pin — while run and ad-hoc claims simply ship no host keys.
	pins KeyPinSource
	// keyGuard is the changed-host-key read the host-bound claims re-apply
	// (the pins source implements it — hosts.Service does); nil fails
	// run and ad-hoc claims closed.
	keyGuard KeyGuardSource
	// knownHosts is the pinned hosts' full public keys (the pins source
	// implements it); nil fails every claim for a pinned host closed.
	knownHosts KnownHostSource
	// bastionPins is the pinned jump hosts' fingerprints and full public
	// keys (backlog 2.40, the pins source implements it); nil ships no
	// bastion pins, a pinned bastion's claim then fails closed.
	bastionPins BastionPinSource
	// bastionGuard is the changed-jump-host read the host-bound claims
	// re-apply (the pins source implements it — hosts.Service does). The
	// claim-side guard is mandatory whenever a rendered route names jump
	// hosts: a nil guard fails the claim closed with the wiring remedy
	// (refuseChangedBastions, excludeChangedBastions), exactly like the
	// host key guard — TestNilBastionGuardFailsClaimsClosed pins it. The
	// enqueue-side rotation guard skips by design; the claim enforces.
	bastionGuard BastionKeyGuardSource
	// claimGuard re-checks a run job at its claim before any payload is
	// built (SetClaimGuard): the run requests service, which refuses the
	// jobs of an approved run request whose run picture changed after the
	// approval. Nil checks nothing — internal/app always sets it.
	claimGuard ClaimGuard
	// test is the optional sink a finished connection_test job's outcome is
	// recorded through (SetTestSink, the same post-construction wiring the
	// sync sink has; the concrete sink is the hosts service).
	test    TestSink
	now     func() time.Time
	rand    io.Reader
	streams *streamRegistry
	cancels *cancelRegistry
	// sync is the optional sink a finished sync_repo job's outcome is
	// recorded through. Nil-safe by design: it is wired after construction
	// by internal/app (SetSyncSink), because the concrete sink is the
	// org-scoped jobs.Service, which itself is built with the queue it
	// reports through.
	sync SyncSink
	// sources is the optional sink the variable sources a successful sync
	// read are recorded through (SetSourceSink, the repos service), and
	// applier what applies them once the finish committed
	// (SetSourceApplier). Both nil-safe.
	sources SourceSink
	applier SourceApplier
	// rotation is the optional sink a completed rotate_key group's outcome
	// flows through (SetRotationFinisher): credentials.Service
	// finalizes the rotation — sealing the pending new key onto the
	// credential or leaving it untouched.
	rotation RotationFinisher
	// broker is the optional SSE fan-out the append path feeds
	// (SetEventBroker): the jobs service owns the in-process subscriber
	// registry and hands it over post-construction, the same circularity
	// the sync sink has. Nil-safe: AppendEvent publishes through the nil
	// receiver, which is a no-op.
	broker *Broker
	// runGroups is the optional port a completed run group is reported
	// through (SetRunGroupSink, run_group.go): the notification outbox.
	runGroups RunGroupSink
	// syncWaiters is the optional port a finished sync tells what waits
	// for it (SetSyncWaiters, sync_waiters.go): run requests made with
	// sync_first.
	syncWaiters SyncWaiters
	// enroll mints and revokes the enrollment tokens of a run that enrols
	// agents, and activity reports both (SetEnrollment, enroll_tokens.go).
	enroll   EnrollmentTokens
	activity ActivityRecorder
	// maxAttempts bounds the requeue of a claim whose build met a database
	// failure (SetMaxAttempts, claim_requeue.go); 0 is DefaultMaxAttempts.
	maxAttempts int
}

// SetSyncSink injects the sink RecordSyncResult calls flow through on the
// finish path. It exists (rather than a constructor parameter) for the
// same circularity tenancy's OrgCreatedHook setter does: the concrete sink
// — the org-scoped jobs.Service — is built after the queue it reports
// through. The queue's Finish never depends on it being set.
func (q *SQLQueue) SetSyncSink(sink SyncSink) { q.sync = sink }

// SetSourceSink injects the sink a successful sync's variable sources are
// recorded through (backlog 7.75), post-construction for the same
// circularity as SetSyncSink: the concrete sink is the repos service,
// built with the jobs service this queue belongs to. A nil sink records
// nothing.
func (q *SQLQueue) SetSourceSink(s SourceSink) { q.sources = s }

// SetSourceApplier injects what applies a repository's new variable
// sources after a successful sync committed. A nil applier applies
// nothing.
func (q *SQLQueue) SetSourceApplier(a SourceApplier) { q.applier = a }

// SetEventBroker injects the SSE subscriber registry the append path
// fans events out through. It exists (rather than a constructor
// parameter) for the same circularity SetSyncSink does: the broker is
// owned by the org-scoped jobs.Service, which is built after the queue
// it tails. The queue's AppendEvent never depends on it being set.
func (q *SQLQueue) SetEventBroker(b *Broker) { q.broker = b }

// SetRepoSource injects the repository resolver a repo playbook's claim
// needs (see the repos field). A nil source makes every repo playbook's
// claim fail closed — a wiring bug, never silently shipped without the
// repo the run must fetch.
func (q *SQLQueue) SetRepoSource(source RepoSource) { q.repos = source }

// SetVaultResolver injects the merge a repo playbook's claim needs to turn
// its repository's and template's own vault identities into the set the
// run actually receives (see the vaultResolver field for why the claim
// path cannot compute this itself).
func (q *SQLQueue) SetVaultResolver(r VaultResolver) { q.vaultResolver = r }

// ClaimGuard is checked at the claim of every run job, after the claim
// committed and before the payload is built. An error fails the job with
// claimRefusedPrefix and the error as its reason, and the claim reports an
// empty queue, as a payload that cannot be built does. It is a port
// because the guard's owner (internal/runrequests) imports this package.
// A guard refuses with ErrApprovalWithdrawn when the run's approval was
// withdrawn (claim_withdrawn.go); that refusal is always written as the
// fixed WithdrawnAtClaimError, which starts with the same prefix.
//
// run is what the claimed job stored from its approval (its pinned
// commit, "" for none, and its enroll list, nil for none); the guard
// compares it with what the approval stored on its request.
//
// ConfirmWithdrawn is asked inside the transaction that would write the
// failure of a job refused with ErrApprovalWithdrawn, before it writes:
// true when the run's request is still not approved, read under a lock
// that makes a concurrent approval wait for that transaction (see
// guardClaim, claim_withdrawn.go). False lets the job be checked again.
type ClaimGuard interface {
	CheckRunClaim(ctx context.Context, orgID, runGroupID uuid.UUID, run ApprovedRun) error
	ConfirmWithdrawn(ctx context.Context, orgID, runGroupID uuid.UUID) (bool, error)
}

// SetClaimGuard injects the claim guard of run jobs (see the claimGuard
// field).
func (q *SQLQueue) SetClaimGuard(g ClaimGuard) { q.claimGuard = g }

// SetKeyPins injects the host-key fingerprint source the claim needs. A
// nil source makes every connection_test claim fail closed (see the pins
// field); run and ad-hoc jobs then ship no host keys.
func (q *SQLQueue) SetKeyPins(source KeyPinSource) {
	q.pins = source
	q.keyGuard, q.knownHosts, q.bastionPins, q.bastionGuard = nil, nil, nil, nil
	if g, ok := source.(KeyGuardSource); ok {
		q.keyGuard = g
	}
	if k, ok := source.(KnownHostSource); ok {
		q.knownHosts = k
	}
	if bp, ok := source.(BastionPinSource); ok {
		q.bastionPins = bp
	}
	if bg, ok := source.(BastionKeyGuardSource); ok {
		q.bastionGuard = bg
	}
}

// SetTestSink injects the sink RecordTest flows through on the finish path,
// the connection-test sibling of SetSyncSink. A nil sink records nothing —
// the wiring gap shows up as a missing test history, never as a failed job.
func (q *SQLQueue) SetTestSink(sink TestSink) { q.test = sink }

// NewSQLQueue wires the queue onto d: the pool for the org-unscoped claim
// path, d itself for the org-scoped payload reads.
func NewSQLQueue(d *db.DB, box Sealer, renderer SnapshotSource, creds CredentialSource, templates TemplateSource, bastions BastionSource, now func() time.Time, rand io.Reader) *SQLQueue {
	return &SQLQueue{
		db: d, box: box, renderer: renderer, creds: creds, templates: templates, bastions: bastions,
		now: now, rand: rand, streams: newStreamRegistry(), cancels: newCancelRegistry(),
	}
}

// Claim picks one queued job of orgID for any of the zones and ships its
// payload. orgID is the claiming worker's own organization: the statement
// filters on it, so a zone id of another organization matches nothing.
//
// One transaction claims the row (FOR UPDATE SKIP LOCKED, see ClaimJob in
// queries/jobs.sql) and marks it running — the brief's claimed state is
// collapsed into running in the same statement, with claimed_at and
// started_at set together: nothing between the two states ever observes a
// job, and the schema's CHECK keeps both spellings legal. The payload is
// built after the commit, so the render never holds the row lock; a
// payload that cannot be built (a broken inventory, a missing credential)
// fails the job with the reason instead of shipping a partial one, and the
// claim reports an empty queue — the worker polls again and gets the next
// job. A build that met a database failure instead gives the job back to
// the queue while it has attempts left (settleUnbuilt, backlog 2.160),
// claimable again after a backoff (backlog 2.164).
//
// An in-process claim never takes a check-mode or pinned job: nobody
// behind it has said it honours the check flag or checks out a commit.
func (q *SQLQueue) Claim(ctx context.Context, orgID uuid.UUID, zones []uuid.UUID, version string) (*Claim, error) {
	return q.claim(ctx, pgtype.UUID{}, orgID, zones, version, nil, ClaimCaps{})
}

// ClaimCaps is what a claiming worker announced about itself.
type ClaimCaps struct {
	// CancelStopsPlay is the worker's word that a cancel stops the play on
	// it (jobs.cancel_stops_play, backlog 2.113).
	CancelStopsPlay bool
	// SupportsCheckMode says that it honours a job's check flag (backlog
	// 3.126): without it the claim never takes a check-mode job.
	SupportsCheckMode bool
	// SupportsPinnedCommit says that it checks out a run's pinned commit
	// instead of the branch tip (spec 2026-11-25 A): without it the claim
	// never takes a pinned job.
	SupportsPinnedCommit bool
}

// ClaimFor is Claim on behalf of an enrolled worker: the claimed row
// records workerID (jobs.worker_id), and only that worker's FinishFor is
// accepted for the job afterwards, and the worker's caps.CancelStopsPlay
// (jobs.cancel_stops_play). A check-mode or pinned job goes only to a
// worker whose caps say it honours it. The gRPC claim path uses this;
// Claim (no binding, and nobody to say whether a cancel stops the play)
// remains for the manager's own in-process callers.
func (q *SQLQueue) ClaimFor(ctx context.Context, workerID, orgID uuid.UUID, zones []uuid.UUID, version string, caps ClaimCaps) (*Claim, error) {
	cancelStopsPlay := caps.CancelStopsPlay
	return q.claim(ctx, pgtype.UUID{Bytes: workerID, Valid: true}, orgID, zones, version, &cancelStopsPlay, caps)
}

func (q *SQLQueue) claim(ctx context.Context, workerID pgtype.UUID, orgID uuid.UUID, zones []uuid.UUID, _ string, cancelStopsPlay *bool, caps ClaimCaps) (*Claim, error) {
	if len(zones) == 0 {
		return nil, nil
	}
	tx, err := q.db.Pool().Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin claim transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A worker's claim is bound to the worker's state at the claim, not
	// only to the interceptor's look at it when the call arrived (backlog
	// 7.36): a revoked worker claims nothing, and a revocation in flight
	// is waited for.
	if workerID.Valid {
		n, err := gen.New(tx).LockActiveWorker(ctx, uuid.UUID(workerID.Bytes))
		if err != nil {
			return nil, fmt.Errorf("lock claiming worker: %w", err)
		}
		if n == 0 {
			return nil, nil
		}
	}
	// Now is the manager's clock, at the database's precision: a job
	// requeued with a backoff (backlog 2.164) is claimable once it has
	// passed, measured on the clock that wrote it, and the claim's
	// claimed_at and started_at carry it, so the reaper measures a claim's
	// age on the clock its cutoff comes from (2.164 fix round 1).
	row, err := gen.New(tx).ClaimJob(ctx, gen.ClaimJobParams{
		WorkerID: workerID, CancelStopsPlay: cancelStopsPlay, OrgID: orgID, ZoneIds: zones,
		SupportsCheckMode: caps.SupportsCheckMode, SupportsPinnedCommit: caps.SupportsPinnedCommit,
		Now: q.now().Truncate(time.Microsecond),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim job: %w", err)
	}
	job := toJob(row)
	if job.Kind == KindRun {
		if err := q.recordClaimVaultIdentities(ctx, tx, job); err != nil {
			return nil, fmt.Errorf("record vault identities: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit claim: %w", err)
	}
	claim := &Claim{Token: ""}
	if job.Kind == KindRun && q.claimGuard != nil {
		refused, err := q.guardClaim(ctx, job)
		if err != nil {
			return nil, err
		}
		if refused {
			return nil, nil
		}
	}
	if err := q.buildPayload(db.WithOrgScope(ctx, job.OrgID), job, &claim.Job); err != nil {
		// The job left this claim while its payload was built (a requeue,
		// perhaps already another claim): the claim is void, and whoever
		// moved the job owns it — failing it here would end a run another
		// worker is running and revoke its tokens.
		if errors.Is(err, errClaimMoved) {
			return nil, nil
		}
		// A database failure requeues the job, anything else fails it
		// (backlog 2.160); the claim answers empty either way.
		return nil, q.settleUnbuilt(ctx, job, "payload", err)
	}
	if job.Kind == KindSyncRepo {
		if err := q.recordSyncedRef(db.WithOrgScope(ctx, job.OrgID), job, claim.Job.GetKindPayload()); err != nil {
			return nil, q.settleUnbuilt(ctx, job, "record", err)
		}
	}
	// A revocation that committed while the payload was being built
	// already requeues this job (it locked the worker's row after the
	// claim's commit); the payload, credentials and all, must not reach
	// the revoked worker anyway (backlog 7.36).
	if workerID.Valid {
		active, err := gen.New(q.db.Pool()).WorkerIsActive(ctx, uuid.UUID(workerID.Bytes))
		if err != nil {
			return nil, fmt.Errorf("re-check claiming worker: %w", err)
		}
		if !active {
			return nil, nil
		}
	}
	token, err := q.newToken()
	if err != nil {
		return nil, err
	}
	claim.Token = token
	// The binding carries the job row's created_at: the append's max(seq)
	// subquery filters chunks by it (backlog 2.50), and the bound append
	// path has no row read of its own to fall back on.
	q.streams.register(job.ID, job.OrgID, token, job.Attempts, job.CreatedAt, q.now())
	return claim, nil
}

// recordClaimVaultIdentities writes job's resolved vault identity set
// (backlog 2.91) through tx — the SAME transaction claim's own ClaimJob
// UPDATE runs in — so the row this transaction commits as 'running' can
// never be observed without its record already alongside it. identities is
// always a JSON array, non-nil, never a bare "null": an inline playbook, or
// a repository and template that name no vault at all, is a real empty
// record, not a missing one (migration 00064's own comment).
//
// A resolution failure (an unresolvable template or repository) is
// swallowed rather than aborting the claim: buildPayload resolves the exact
// same thing again moments later, after commit, and fails the claimed job
// through the ordinary terminal path when it genuinely cannot be built.
// Aborting the claim here instead would roll the whole transaction back and
// leave the row stuck at 'queued' — reclaimed and retried forever, since
// nothing would ever mark it done. Only a failure of the UPDATE itself
// (the actual write to this transaction's own row) is treated as fatal,
// because that one has no second chance to run.
func (q *SQLQueue) recordClaimVaultIdentities(ctx context.Context, tx pgx.Tx, job Job) error {
	identities, err := q.resolveClaimVaultIdentities(ctx, job)
	if err != nil {
		return nil //nolint:nilerr // best-effort; see the function's own comment
	}
	b, err := json.Marshal(identities)
	if err != nil {
		return fmt.Errorf("encode vault identities: %w", err)
	}
	if err := gen.New(tx).RecordVaultIdentities(ctx, gen.RecordVaultIdentitiesParams{ID: job.ID, Identities: b}); err != nil {
		return fmt.Errorf("persist resolved vault identities: %w", err)
	}
	return nil
}

// resolveClaimVaultIdentities is resolveVaultIdentities' own merge (the
// repository's and template's labelled sets, the template winning a label
// collision — spec decision 2) without opening any secret: this runs ahead
// of the claim's commit, while the row's lock is held, and a vault
// credential's OpenSecret call has no business inside that window.
// buildPayload re-resolves the identical merge after commit to actually
// reveal the secrets the worker needs; the two calls can only disagree if
// the repository or template changes in the instant between them, which is
// not the drift this backlog row is about (that is a repository edited
// days later, long after this job is no longer "claiming").
//
// The return value is always non-nil: an inline playbook, or a repo and
// template naming no vault identity, resolves to an empty slice — a real
// answer, not "nothing to report" — so the only nil this ever returns
// travels with a non-nil error.
func (q *SQLQueue) resolveClaimVaultIdentities(ctx context.Context, job Job) ([]VaultIdentity, error) {
	if job.TemplateID == nil {
		return []VaultIdentity{}, nil
	}
	scoped := db.WithOrgScope(ctx, job.OrgID)
	tmpl, err := q.templates.TemplateLookup(scoped, job.OrgID, *job.TemplateID)
	if err != nil {
		return nil, fmt.Errorf("look up template: %w", err)
	}
	repoID, _, isRepo := parsePlaybookRef(playbookRef(tmpl))
	if !isRepo {
		return []VaultIdentity{}, nil
	}
	if q.repos == nil {
		return nil, fmt.Errorf("repo playbook %s: no repo source wired", repoID)
	}
	repo, err := q.repos.Get(scoped, job.OrgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("resolve repo %s: %w", repoID, err)
	}
	if len(repo.VaultIdentities) == 0 && len(tmpl.VaultIdentities) == 0 {
		return []VaultIdentity{}, nil
	}
	if q.vaultResolver == nil {
		return nil, fmt.Errorf("repo playbook %s: no vault resolver wired", repoID)
	}
	return q.vaultResolver.ResolveVaultIdentities(repo.VaultIdentities, tmpl.VaultIdentities), nil
}

func (q *SQLQueue) newToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := io.ReadFull(q.rand, buf); err != nil {
		return "", fmt.Errorf("generate binding token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// failJob marks a claimed job errored after a failed payload build. The
// error text names hosts, groups and ids only — the payload builders never
// put secret material into an error. It is a terminal transition like any
// other (see terminate): the sealed payload is wiped and the sinks run, so
// an unbuildable bootstrap or rotation job neither keeps its secret at rest
// nor leaves its rotation group unfinalized.
//
// The write is bound to the claim's attempt (backlog 2.164): a job a
// revocation or the reaper took back and another claim took meanwhile is
// that claim's, and failing it would end a live run; it is left alone.
func (q *SQLQueue) failJob(ctx context.Context, job Job, cause error) error {
	_, err := q.terminate(ctx, terminalTransition{
		jobID: job.ID, status: StatusError, errText: cause.Error(),
		from: []Status{StatusRunning}, attempt: job.Attempts,
	})
	if err != nil {
		return fmt.Errorf("mark job errored: %w", err)
	}
	return nil
}

// buildPayload assembles the workerpb.Job for one claimed job into out:
// the rendered snapshot (secrets revealed) for the job's scope, the
// connection map, every referenced credential's opened secret, and the
// kind-specific payload. ctx must already carry the job's org scope
// (db.WithOrgScope). The result travels only inside the claim response —
// never log it. It writes through out because a protobuf message must
// never be copied by value (vet copylocks).
func (q *SQLQueue) buildPayload(ctx context.Context, job Job, out *workerpb.Job) error {
	// Only a template run can be a dry run (backlog 3.126); any other
	// kind's claim has no check flag and would run for real.
	if job.CheckMode && job.Kind != KindRun {
		return invalidDryRun("%s job %s is marked check mode", job.Kind, job.ID)
	}
	// Likewise only a template run can be pinned to a commit; the run's
	// own check (its playbook must come from a repository) follows below.
	if job.Kind != KindRun {
		if err := checkClaimPin(job, false); err != nil {
			return err
		}
	}
	// A connection_test job is also deliberately not snapshot-bound: the
	// probe target is fully resolved into the kind payload at claim time —
	// the effective connection comes from the same rendered route run jobs
	// claim, but the probe consumes a self-contained payload and the
	// inventory document (hostvars with revealed secrets) is discarded.
	if job.Kind == KindConnectionTest {
		kindPayload, hostKeys, bastionKeys, err := q.connectionTestPayload(ctx, job)
		if err != nil {
			return err
		}
		var redact redactSet
		redact.addKindPayload(kindPayload)
		*out = workerpb.Job{
			Id: job.ID.String(), Kind: string(job.Kind),
			OrgId: job.OrgID.String(), ZoneId: job.ZoneID.String(),
			InventoryDoc: "{}", HostKeys: hostKeys, BastionHostKeys: bastionKeys, KindPayload: kindPayload,
			Redact: redact.list,
		}
		return nil
	}
	// The bootstrap and rotate_key jobs are self-contained the same way:
	// the kind payload carries the target, the one-time login (bootstrap)
	// or the old credential and pending new key (rotate_key), and the
	// pinned host key — the worker's executors reshape the claim into a
	// one-host run and drive the embedded system playbooks. The rendered
	// route resolves the target's connection (address, port, jump chain);
	// the inventory document is discarded.
	if job.Kind == KindBootstrap || job.Kind == KindRotateKey || job.Kind == KindRevokeKey {
		kindPayload, pins, err := q.systemPayload(ctx, job)
		if err != nil {
			return err
		}
		var redact redactSet
		redact.addKindPayload(kindPayload)
		*out = workerpb.Job{
			Id: job.ID.String(), Kind: string(job.Kind),
			OrgId: job.OrgID.String(), ZoneId: job.ZoneID.String(),
			InventoryDoc:      "{}",
			HostKeys:          pins.fingerprints,
			KnownHosts:        pins.publicKeys,
			BastionHostKeys:   pins.bastionFPs,
			BastionKnownHosts: pins.bastionPubs,
			KindPayload:       kindPayload,
			Redact:            redact.list,
		}
		return nil
	}
	// A sync_repo job is deliberately not host-bound: it touches no managed
	// host, so the whole host-bound payload machinery — the inventory
	// snapshot, connections and opened credentials — is skipped. A broken
	// jump chain or an empty org must never fail a git sync, and no
	// inventory secrets ship on a job that cannot use them. The claim-time
	// enrichment (Task 11) resolves the repository the job syncs — url,
	// branch, subpath and the git credential as `git:<repo-id>` — the same
	// way a repo playbook's run claim carries its fetch target. Every sync
	// asks for the playbook texts (backlog 3.127): this manager stores
	// them; an older one never asks, so its workers never send them.
	if job.Kind == KindSyncRepo {
		kindPayload, credentials, err := q.syncRepoPayload(ctx, job)
		if err != nil {
			return err
		}
		var redact redactSet
		for _, c := range credentials {
			redact.addSecretJSON(c)
		}
		*out = workerpb.Job{
			Id: job.ID.String(), Kind: string(job.Kind),
			OrgId: job.OrgID.String(), ZoneId: job.ZoneID.String(),
			InventoryDoc: "{}", Credentials: credentials, KindPayload: kindPayload,
			Redact:            redact.list,
			WantPlaybookTexts: true,
		}
		return nil
	}
	// The claim renders EXACTLY the job's own hosts (final review C1). The
	// template's scope was resolved at enqueue time and split per zone into
	// job.HostIDs — rendering the template scope again here would run every
	// zone's job against every zone's hosts, widen a retry back to the whole
	// template and resurrect hosts the enqueue excluded for a changed host
	// key. An empty host list is a corrupt row, never "the whole org".
	if len(job.HostIDs) == 0 {
		return fmt.Errorf("%w: %s job %s carries no target hosts", ErrInvalidInput, job.Kind, job.ID)
	}
	hostIDs, err := q.excludeChangedAtClaim(ctx, job)
	if err != nil {
		return err
	}
	scope := render.Scope{HostIDs: hostIDs}
	playbook, limit, sshUser := "", "", ""
	// vaultIdentities is the run's resolved vault identity set (spec
	// decision 2), nil for every claim whose playbook is inline or whose
	// repository and template name no vault credential — which is almost
	// all of them.
	var vaultIdentities []*workerpb.VaultIdentity
	// templateVault is the template's own vault identities, captured here
	// because tmpl itself goes out of scope at the end of this block but
	// the repo-kind payload below — built after this block, once the
	// playbook ref names a repository — needs it to resolve against the
	// repository's own set.
	var templateVault []VaultIdentity
	var extraVars map[string]string
	var defaultCred *uuid.UUID
	var redact redactSet
	var check claimCheck
	// enrol: the claim hands the run's confirmed hosts enrollment tokens
	// (enroll_tokens.go), decided against the template as it is now.
	enrol := false
	if job.Kind == KindRun {
		if job.TemplateID == nil {
			return fmt.Errorf("run job %s carries no template", job.ID)
		}
		tmpl, err := q.templates.TemplateLookup(ctx, job.OrgID, *job.TemplateID)
		if err != nil {
			return fmt.Errorf("look up template: %w", err)
		}
		playbook = playbookRef(tmpl)
		templateVault = tmpl.VaultIdentities
		enrol = enrols(job, tmpl)
		// The template's limit stays an ansible host pattern applied on top
		// of the job's rendered hosts: it can only narrow a job, never widen
		// it past job.HostIDs (the inventory holds nothing else). A run
		// request's own sealed overrides (schedules, webhooks, "run now
		// with overrides") replace the limit and are overlaid onto the
		// extra vars before either check below runs.
		ov, err := q.runOverrides(job)
		if err != nil {
			return err
		}
		// A dry run's flags, and its draft in place of the stored playbook
		// (backlog 3.126): only for a check-mode row.
		if check, err = checkClaim(job, tmpl, ov); err != nil {
			return err
		}
		if check.playbook != nil {
			playbook = *check.playbook
		}
		limit = tmpl.Limit
		if ov != nil && ov.Limit != nil {
			limit = *ov.Limit
		}
		if err := ov.checkLimit(); err != nil {
			return err
		}
		if err := ov.checkUntrusted(job.Trigger); err != nil {
			return err
		}
		varsRaw, err := mergeExtraVars(tmpl.ExtraVars, ov)
		if err != nil {
			return err
		}
		// The worker gets the untrusted values marked unsafe for Ansible
		// (final review C1); redaction below reads the plain values.
		wireRaw, err := mergeExtraVars(tmpl.ExtraVars, ov.inert())
		if err != nil {
			return err
		}
		// Only the values of active fields are sent (spec 7.75 goal 3): a
		// value under an inactive or removed field — stored, or named by an
		// override — never reaches the worker, neither as an extra var nor
		// in the redact list. Every check below reads the filtered vars.
		if varsRaw, err = sendableVars(tmpl.ExtraVarsSchema, varsRaw); err != nil {
			return err
		}
		if wireRaw, err = sendableVars(tmpl.ExtraVarsSchema, wireRaw); err != nil {
			return err
		}
		if extraVars, err = stringMap(wireRaw); err != nil {
			return fmt.Errorf("template extra vars: %w", err)
		}
		// An untrusted run's markers only hold while Ansible loads the
		// whole document as JSON: a malformed "__ansible" object anywhere —
		// the template's own values included — would make it fall back to
		// YAML and drop them (final re-review New Breakage 1).
		if ov.varsUntrusted() {
			if err := checkWireMarkers(wireRaw, ov.untrustedOrigin(job.Trigger)); err != nil {
				return err
			}
		}
		// A template stored before the connection-security variables were
		// refused must not run with them (re-review N1). The merged map is
		// checked, so an override cannot smuggle one in either.
		for name := range extraVars {
			if ansiblevars.Forbidden(name) {
				return fmt.Errorf("%w: template extra var %s is a reserved name (connection security or Ansible's own markers); remove it from the template", ErrInvalidInput, name)
			}
		}
		if err := redact.addExtraVarSecrets(tmpl.ExtraVarsSchema, varsRaw); err != nil {
			return err
		}
		// What the lookup opened was sealed, so it is a secret whatever
		// field it sits under (spec 7.75 owner decision 4).
		redact.add(tmpl.OpenedSecrets...)
		if tmpl.CredentialID != nil {
			defaultCred = tmpl.CredentialID
			c, err := q.creds.Get(ctx, job.OrgID, *tmpl.CredentialID)
			if err != nil {
				return fmt.Errorf("look up template credential: %w", err)
			}
			sshUser = c.Username
		}
	}
	inv, err := q.renderer.Snapshot(ctx, job.OrgID, scope)
	if err != nil {
		return fmt.Errorf("render snapshot: %w", err)
	}
	// The block-on-mismatch for jump hosts (backlog 2.40): a host whose
	// route dials a bastion whose LATEST hop observation reports a changed
	// key is dropped from the scope, exactly like a host whose own key
	// changed — the connection cannot be trusted, whatever the target's
	// key says. A route knowledge gap has no cheaper honest check: the
	// routes are the rendered connections, known only here. The guard is
	// mandatory for host-bound claims — an unwired guard fails the claim
	// closed, like the host key guard.
	kept, err := q.excludeChangedBastions(ctx, job, scope.HostIDs, inv)
	if err != nil {
		return err
	}
	if len(kept) < len(scope.HostIDs) {
		if len(kept) == 0 {
			return fmt.Errorf("%w: job %s", ErrHostKeyChanged, job.ID)
		}
		inv, err = q.renderer.Snapshot(ctx, job.OrgID, render.Scope{HostIDs: kept})
		if err != nil {
			return fmt.Errorf("render snapshot: %w", err)
		}
	}
	connections := make(map[string]string, len(inv.Connections))
	credIDs := map[uuid.UUID]bool{}
	if defaultCred != nil {
		credIDs[*defaultCred] = true
	}
	for name, c := range inv.Connections {
		// The connection the claim ships carries the EFFECTIVE login
		// credential: the host's own, or the template's default when the
		// host has none — the worker maps it to the key file it writes.
		if c.CredentialID == nil && defaultCred != nil {
			c.CredentialID = defaultCred
		}
		if c.CredentialID != nil {
			credIDs[*c.CredentialID] = true
		}
		// The rendered chain names bastion ids; each one's login
		// credential must ship too, or the worker cannot hop. The claim
		// also carries the ids themselves, aligned with the bastions
		// list, so the worker can map each hop's key file.
		bastionCredIDs := make([]string, 0, len(c.Bastions))
		for _, bastionID := range c.Bastions {
			bastion, err := q.bastions.GetBastion(ctx, job.OrgID, bastionID)
			if err != nil {
				return fmt.Errorf("resolve bastion %s: %w", bastionID, err)
			}
			if bastion.CredentialID != nil {
				credIDs[*bastion.CredentialID] = true
				bastionCredIDs = append(bastionCredIDs, bastion.CredentialID.String())
			} else {
				bastionCredIDs = append(bastionCredIDs, "")
			}
		}
		b, err := json.Marshal(claimConnection{
			HostID: c.HostID, CredentialID: c.CredentialID, Bastions: c.Bastions,
			BastionCredentialIDs: bastionCredIDs, BastionSource: c.BastionSource,
		})
		if err != nil {
			return fmt.Errorf("encode connection for host %s: %w", name, err)
		}
		connections[name] = string(b)
	}
	credentials := make(map[string]string, len(credIDs))
	for id := range credIDs {
		secret, err := q.creds.OpenSecret(ctx, job.OrgID, id)
		if err != nil {
			return fmt.Errorf("open credential %s: %w", id, err)
		}
		b, err := json.Marshal(secret)
		if err != nil {
			return fmt.Errorf("encode credential %s: %w", id, err)
		}
		credentials[id.String()] = string(b)
	}
	kindPayload := ""
	repoID, sub, isRepo := parsePlaybookRef(playbook)
	if err := checkClaimPin(job, isRepo); err != nil {
		return err
	}
	if job.Kind != KindRun {
		if kindPayload, err = q.openKindPayload(job); err != nil {
			return err
		}
	} else if isRepo {
		// A repo playbook's claim carries the repository the worker must
		// fetch (the claim-time enrichment the Task 6 review flagged) and
		// the repo's git credential as `git:<repo-id>`: the worker clones
		// itself, and it needs url, branch and the playbook's file path.
		var err error
		if kindPayload, vaultIdentities, err = q.repoKindPayload(ctx, job, repoID, sub, credentials, templateVault); err != nil {
			return err
		}
	}
	templateID := ""
	if job.TemplateID != nil {
		templateID = job.TemplateID.String()
	}
	pins, err := q.claimHostKeys(ctx, job, inv.Connections)
	if err != nil {
		return err
	}
	// Minted last, once nothing else can fail the build: each token goes
	// into its own host's variables and inv.Secrets, nowhere else.
	if enrol {
		if err := q.handOverEnrollTokens(ctx, job, &inv, limit); err != nil {
			return err
		}
	}
	doc, err := json.Marshal(inv.Doc)
	if err != nil {
		return fmt.Errorf("encode inventory document: %w", err)
	}
	for _, c := range credentials {
		redact.addSecretJSON(c)
	}
	redact.add(inv.Secrets...)
	*out = workerpb.Job{
		Id: job.ID.String(), Kind: string(job.Kind),
		OrgId: job.OrgID.String(), ZoneId: job.ZoneID.String(),
		TemplateId: templateID, Playbook: playbook, Limit: limit,
		ExtraVars: extraVars, SshUsername: sshUser,
		InventoryDoc: string(doc), Connections: connections, Credentials: credentials,
		HostKeys:          pins.fingerprints,
		KnownHosts:        pins.publicKeys,
		BastionHostKeys:   pins.bastionFPs,
		BastionKnownHosts: pins.bastionPubs,
		KindPayload:       kindPayload,
		VaultIdentities:   vaultIdentities,
		Redact:            redact.list,
		Check:             check.check,
		Diff:              check.diff,
		Tags:              check.tags,
	}
	return nil
}

// excludeChangedAtClaim re-applies the enqueue's block-on-mismatch (spec §5)
// at claim time: a host whose latest connection test reports a changed key
// after the job was enqueued must not be dialed. Hosts are dropped from the
// job's scope; when none is left the claim fails the job with
// ErrHostKeyChanged. The guard is mandatory for host-bound claims — an
// unwired guard fails closed.
func (q *SQLQueue) excludeChangedAtClaim(ctx context.Context, job Job) ([]uuid.UUID, error) {
	if q.keyGuard == nil {
		return nil, fmt.Errorf("%s claim %s: no host key guard wired", job.Kind, job.ID)
	}
	changed, err := q.keyGuard.ChangedHosts(ctx, job.OrgID, job.HostIDs)
	if err != nil {
		return nil, fmt.Errorf("resolve changed host keys: %w", err)
	}
	kept := make([]uuid.UUID, 0, len(job.HostIDs))
	for _, id := range job.HostIDs {
		if !changed[id] {
			kept = append(kept, id)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("%w: job %s", ErrHostKeyChanged, job.ID)
	}
	return kept, nil
}

// excludeChangedBastions is the block-on-mismatch for jump hosts (backlog
// 2.40): every host whose rendered route dials a bastion whose LATEST hop
// observation reports a changed key is dropped — the connection through it
// cannot be trusted, whatever the target's own key says. Hosts the
// snapshot renders no connection for are untouched: they fail the claim on
// their own terms. The guard is mandatory for host-bound claims — an
// unwired guard fails closed, exactly like the host key guard
// (excludeChangedAtClaim).
func (q *SQLQueue) excludeChangedBastions(ctx context.Context, job Job, scope []uuid.UUID, inv render.Inventory) ([]uuid.UUID, error) {
	if q.bastionGuard == nil {
		return nil, fmt.Errorf("%s claim %s: no bastion key guard wired", job.Kind, job.ID)
	}
	bastionIDs := map[uuid.UUID]bool{}
	for _, c := range inv.Connections {
		for _, id := range c.Bastions {
			bastionIDs[id] = true
		}
	}
	if len(bastionIDs) == 0 {
		return scope, nil
	}
	ids := make([]uuid.UUID, 0, len(bastionIDs))
	for id := range bastionIDs {
		ids = append(ids, id)
	}
	changed, err := q.bastionGuard.ChangedBastions(ctx, job.OrgID, ids)
	if err != nil {
		return nil, fmt.Errorf("resolve changed bastion keys: %w", err)
	}
	blocked := map[uuid.UUID]bool{}
	for _, c := range inv.Connections {
		for _, id := range c.Bastions {
			if changed[id] {
				blocked[c.HostID] = true
				break
			}
		}
	}
	if len(blocked) == 0 {
		return scope, nil
	}
	kept := make([]uuid.UUID, 0, len(scope))
	for _, id := range scope {
		if !blocked[id] {
			kept = append(kept, id)
		}
	}
	return kept, nil
}

// claimPins is what a host-bound claim ships about pinned host keys: the
// maps for the hosts are keyed by host NAME, the jump hosts' (backlog 2.40)
// by bastion id. The fingerprints (host_keys / bastion_host_keys) are what
// the probe compares, the full public keys (known_hosts /
// bastion_known_hosts) what the worker writes into the run's known_hosts.
type claimPins struct {
	fingerprints map[string]string
	publicKeys   map[string]string
	bastionFPs   map[string]string
	bastionPubs  map[string]string
}

// claimHostKeys collects the pins of the job's rendered hosts and their
// routes' jump hosts. Every pinned host AND pinned bastion must come with
// its full public key: the worker enforces a pin through known_hosts, which
// a fingerprint cannot fill. A pin made before full keys were recorded
// fails the claim with the remedy (a connection test confirming the pin
// stores the key); so does an unwired key source.
func (q *SQLQueue) claimHostKeys(ctx context.Context, job Job, conns map[string]render.Connection) (claimPins, error) {
	out := claimPins{
		fingerprints: map[string]string{}, publicKeys: map[string]string{},
		bastionFPs: map[string]string{}, bastionPubs: map[string]string{},
	}
	if len(conns) == 0 {
		return out, nil
	}
	if q.pins == nil {
		return claimPins{}, fmt.Errorf("%s claim %s: no host key pin source wired", job.Kind, job.ID)
	}
	ids := make([]uuid.UUID, 0, len(conns))
	names := make(map[uuid.UUID][]string, len(conns))
	bastionIDs := map[uuid.UUID]bool{}
	for name, c := range conns {
		if _, seen := names[c.HostID]; !seen {
			ids = append(ids, c.HostID)
		}
		names[c.HostID] = append(names[c.HostID], name)
		for _, id := range c.Bastions {
			bastionIDs[id] = true
		}
	}
	pinned, err := q.pins.PinnedKeys(ctx, job.OrgID, ids)
	if err != nil {
		return claimPins{}, fmt.Errorf("resolve host key pins: %w", err)
	}
	// The jump hosts the routes dial: pinned ones ship with the claim.
	bastionList := make([]uuid.UUID, 0, len(bastionIDs))
	for id := range bastionIDs {
		bastionList = append(bastionList, id)
	}
	slices.SortFunc(bastionList, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if len(pinned) == 0 && len(bastionList) == 0 {
		return out, nil
	}
	if q.knownHosts == nil {
		return claimPins{}, fmt.Errorf("%s claim %s: no pinned host key source wired", job.Kind, job.ID)
	}
	keys, err := q.knownHosts.PinnedPublicKeys(ctx, job.OrgID, ids)
	if err != nil {
		return claimPins{}, fmt.Errorf("resolve pinned host public keys: %w", err)
	}
	for hostID, fingerprint := range pinned {
		pub := keys[hostID]
		if pub == "" {
			return claimPins{}, fmt.Errorf("host %s was pinned before full host keys were recorded, so its pin cannot be enforced: run a connection test for the host (it completes the pin) and retry", hostID)
		}
		for _, name := range names[hostID] {
			out.fingerprints[name] = fingerprint
			out.publicKeys[name] = pub
		}
	}
	if len(bastionList) > 0 {
		if q.bastionPins == nil {
			return claimPins{}, fmt.Errorf("%s claim %s: no bastion key pin source wired", job.Kind, job.ID)
		}
		bastionPins, err := q.bastionPins.PinnedBastionKeys(ctx, job.OrgID, bastionList)
		if err != nil {
			return claimPins{}, fmt.Errorf("resolve bastion key pins: %w", err)
		}
		if len(bastionPins) > 0 {
			bastionPubs, err := q.bastionPins.PinnedBastionPublicKeys(ctx, job.OrgID, bastionList)
			if err != nil {
				return claimPins{}, fmt.Errorf("resolve pinned bastion public keys: %w", err)
			}
			for id, fingerprint := range bastionPins {
				pub := bastionPubs[id]
				if pub == "" {
					return claimPins{}, fmt.Errorf("jump host %s was pinned before full jump host keys were recorded, so its pin cannot be enforced: run a connection test routed through it (it completes the pin) and retry", id)
				}
				out.bastionFPs[id.String()] = fingerprint
				out.bastionPubs[id.String()] = pub
			}
		}
	}
	return out, nil
}

// connectionTestPayload resolves the job's single host into the
// self-contained kind payload the sshprobe executor consumes:
//
//	{"host":{"id","name","address","port","username"},
//	 "credential":"<revealed Secret JSON or empty>",
//	 "bastions":[{"id","address","port","username","credential":"<Secret JSON>"}…]}
//
// The effective connection — login credential and jump chain — comes from
// the same rendered snapshot run jobs claim, so the probe tests exactly
// the route a run would take (host SSH setting → group → zone → none, the
// bastion's own chain expanded). Nothing secret ships outside the payload:
// the inventory document is discarded, and the credentials map stays
// empty. The second return is the host_keys map: the pinned fingerprint
// for the host when it carries one. The third is the bastion_host_keys
// map: each hop's pinned fingerprint (backlog 2.40) — the probe verifies
// the chain hop by hop and reports what it observed, TOFU per hop.
func (q *SQLQueue) connectionTestPayload(ctx context.Context, job Job) (string, map[string]string, map[string]string, error) {
	if len(job.HostIDs) != 1 {
		return "", nil, nil, fmt.Errorf("%w: connection_test targets exactly one host, job %s carries %d", ErrInvalidInput, job.ID, len(job.HostIDs))
	}
	// The pin needs the hosts store: nil pins source is a wiring bug that
	// would silently run the probe unpinned — fail closed.
	if q.pins == nil {
		return "", nil, nil, fmt.Errorf("connection test claim: no host key pin source wired")
	}
	hostID := job.HostIDs[0]
	inv, err := q.renderer.Snapshot(ctx, job.OrgID, render.Scope{HostIDs: job.HostIDs})
	if err != nil {
		return "", nil, nil, fmt.Errorf("render connection: %w", err)
	}
	var conn render.Connection
	connName := ""
	for name, c := range inv.Connections {
		if c.HostID == hostID {
			conn, connName = c, name
			break
		}
	}
	if connName == "" {
		return "", nil, nil, fmt.Errorf("connection test %s: host %s renders no connection (not managed, or scope mismatch)", job.ID, hostID)
	}
	host := probeHost{
		ID:      hostID,
		Name:    connName,
		Address: connAddress(inv.Doc, connName),
	}
	if host.Address == "" {
		host.Address = host.Name
	}
	host.Port, host.Username = connPortAndUser(inv.Doc, connName)

	// A rotation group's follow-up test carries the pending new key sealed
	// in its own payload: the probe authenticates with the NEW key, so the
	// group's verification is genuinely about the rotation's outcome — the
	// credential row still holds the old secret until the group finalizes.
	// The only writer of such a payload is the rotation enqueue; any other
	// (or unparseable) payload keeps the rendered credential, and a sealed
	// payload that does not open under this job's AAD still fails the claim.
	override := credentials.Secret{}
	if len(job.Payload) > 0 {
		plain, err := q.openKindPayload(job)
		if err != nil {
			return "", nil, nil, err
		}
		var rp rotationJobPayload
		if json.Unmarshal([]byte(plain), &rp) == nil && rp.CredentialID != uuid.Nil && rp.NewPrivateKey.PrivateKey != "" {
			override = rp.NewPrivateKey
			// The new key was installed for the account runs log in as —
			// the same resolution the rotate_key payload uses
			// (rotationAccount, backlog 7.33).
			if cred, err := q.creds.Get(ctx, job.OrgID, rp.CredentialID); err == nil {
				host.Username = rotationAccount(host.Username, cred.Username)
			}
		}
	}

	// The login credential and every hop's credential are opened here;
	// they travel only inside the kind payload.
	credential := ""
	switch {
	case override.PrivateKey != "":
		secret, err := secretJSON(override)
		if err != nil {
			return "", nil, nil, err
		}
		credential = secret
	case conn.CredentialID != nil:
		secret, err := q.creds.OpenSecret(ctx, job.OrgID, *conn.CredentialID)
		if err != nil {
			return "", nil, nil, fmt.Errorf("open credential %s: %w", *conn.CredentialID, err)
		}
		if credential, err = secretJSON(secret); err != nil {
			return "", nil, nil, err
		}
	}
	hops := make([]probeBastion, 0, len(conn.Bastions))
	for _, bastionID := range conn.Bastions {
		b, err := q.bastions.GetBastion(ctx, job.OrgID, bastionID)
		if err != nil {
			return "", nil, nil, fmt.Errorf("resolve bastion %s: %w", bastionID, err)
		}
		hopCredential := ""
		if b.CredentialID != nil {
			secret, err := q.creds.OpenSecret(ctx, job.OrgID, *b.CredentialID)
			if err != nil {
				return "", nil, nil, fmt.Errorf("open bastion credential %s: %w", *b.CredentialID, err)
			}
			if hopCredential, err = secretJSON(secret); err != nil {
				return "", nil, nil, err
			}
		}
		hops = append(hops, probeBastion{ID: bastionID, Address: b.Address, Port: b.Port, Username: b.Username, Credential: hopCredential})
	}

	// The pinned fingerprints: the host's own, and every hop's (backlog
	// 2.40) — the probe compares and reports per hop.
	hostKeys := map[string]string{}
	pinned, err := q.pins.PinnedKeys(ctx, job.OrgID, []uuid.UUID{hostID})
	if err != nil {
		return "", nil, nil, fmt.Errorf("resolve host key pins: %w", err)
	}
	if fingerprint, ok := pinned[hostID]; ok {
		hostKeys[connName] = fingerprint
	}
	bastionKeys := map[string]string{}
	if len(conn.Bastions) > 0 {
		if q.bastionPins == nil {
			return "", nil, nil, fmt.Errorf("connection test claim %s: no bastion key pin source wired", job.ID)
		}
		bastionPins, err := q.bastionPins.PinnedBastionKeys(ctx, job.OrgID, conn.Bastions)
		if err != nil {
			return "", nil, nil, fmt.Errorf("resolve bastion key pins: %w", err)
		}
		for id, fingerprint := range bastionPins {
			bastionKeys[id.String()] = fingerprint
		}
	}

	payload := map[string]any{"host": host, "credential": credential, "bastions": hops}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", nil, nil, fmt.Errorf("encode connection-test kind payload: %w", err)
	}
	return string(b), hostKeys, bastionKeys, nil
}

// probeHost is the host object of the kind payload.
type probeHost struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Address  string    `json:"address"`
	Port     int       `json:"port"`
	Username string    `json:"username"`
}

// probeBastion is one hop of the kind payload's chain, its credential
// inline as Secret JSON (or empty when the hop carries none).
type probeBastion struct {
	ID         uuid.UUID `json:"id"`
	Address    string    `json:"address"`
	Port       int       `json:"port"`
	Username   string    `json:"username"`
	Credential string    `json:"credential"`
}

// connAddress reads the host's ansible_host from the rendered snapshot —
// the address ansible itself will dial — whether plain or in the inert
// form.
func connAddress(doc map[string]any, name string) string {
	vars, _ := docHostVars(doc)[name]
	if vars == nil {
		return ""
	}
	switch v := vars["ansible_host"].(type) {
	case string:
		return v
	case map[string]any:
		// The inert form the renderer emits (decision D7).
		s, _ := v["__ansible_unsafe"].(string)
		return s
	}
	return ""
}

// connPortAndUser reads the host's effective port and login user the same
// way the renderer wrote them: ansible_port only when it differs from the
// default, ansible_user from the host's own setting or its credential.
func connPortAndUser(doc map[string]any, name string) (port int, username string) {
	vars, _ := docHostVars(doc)[name]
	if vars != nil {
		switch v := vars["ansible_port"].(type) {
		case int:
			port = v
		case float64:
			port = int(v)
		}
		username, _ = vars["ansible_user"].(string)
	}
	if port == 0 {
		port = sshconf.DefaultPort
	}
	return port, username
}

func docHostVars(doc map[string]any) map[string]map[string]any {
	meta, _ := doc["_meta"].(map[string]any)
	hostvars, _ := meta["hostvars"].(map[string]any)
	out := map[string]map[string]any{}
	for name, v := range hostvars {
		m, _ := v.(map[string]any)
		out[name] = m
	}
	return out
}

// secretJSON encodes a revealed secret as its JSON form, the claim's wire
// format for credential strings.
func secretJSON(secret credentials.Secret) (string, error) {
	b, err := json.Marshal(secret)
	if err != nil {
		return "", fmt.Errorf("encode credential: %w", err)
	}
	return string(b), nil
}

// playbookRef renders the playbook reference the worker resolves: an
// editor playbook ships inline, a repo playbook as "repo:<repo-id>:<path>".
func playbookRef(t TemplateRow) string {
	if t.PlaybookRepo != nil {
		return "repo:" + t.PlaybookRepo.String() + ":" + t.PlaybookPath
	}
	return t.PlaybookInline
}

// parsePlaybookRef splits a playbook reference into its repo id and the
// playbook's path; a reference without the repo: prefix is inline (not a
// repo, no error).
func parsePlaybookRef(ref string) (uuid.UUID, string, bool) {
	rest, isRepo := strings.CutPrefix(ref, "repo:")
	if !isRepo {
		return uuid.Nil, "", false
	}
	idStr, sub, ok := strings.Cut(rest, ":")
	if !ok {
		return uuid.Nil, "", true
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return uuid.Nil, "", true
	}
	return id, sub, true
}

// repoKindPayload resolves a repo playbook's repository into the claim's
// kind payload, opens the repo's git credential into the credentials map
// as `git:<repo-id>`, and resolves the run's vault identities: the
// repository's own labelled set unioned with templateVault, the template's
// own (spec decision 2 — the template wins a label collision). A missing
// repo source is a wiring bug and fails closed; an unknown repository is a
// dangling playbook reference (the playbooks table's foreign key keeps the
// window narrow).
func (q *SQLQueue) repoKindPayload(ctx context.Context, job Job, repoID uuid.UUID, path string, credentials map[string]string, templateVault []VaultIdentity) (string, []*workerpb.VaultIdentity, error) {
	if q.repos == nil {
		return "", nil, fmt.Errorf("repo playbook %s: no repo source wired", repoID)
	}
	repo, err := q.repos.Get(ctx, job.OrgID, repoID)
	if err != nil {
		return "", nil, fmt.Errorf("resolve repo %s: %w", repoID, err)
	}
	// The claim carries both: "subpath" (the repository's subpath joined
	// with the playbook path, what the run executes) and "repo_subpath" (the
	// repository's own, "" without one, always present), from which the
	// worker derives the requirements root. An older manager sends only
	// "subpath"; the worker then derives the repository's part from it.
	sub := repo.Subpath
	if sub == "" {
		sub = path
	} else if path != "" {
		sub += "/" + path
	}
	if repo.CredentialID != nil {
		secret, err := q.creds.OpenSecret(ctx, job.OrgID, *repo.CredentialID)
		if err != nil {
			return "", nil, fmt.Errorf("open repo credential %s: %w", *repo.CredentialID, err)
		}
		b, err := json.Marshal(secret)
		if err != nil {
			return "", nil, fmt.Errorf("encode repo credential %s: %w", *repo.CredentialID, err)
		}
		credentials["git:"+repoID.String()] = string(b)
	}
	identities, err := q.resolveVaultIdentities(ctx, job, repoID, repo.VaultIdentities, templateVault, credentials)
	if err != nil {
		return "", nil, err
	}
	payload := map[string]any{"repo": map[string]any{
		"id": repoID.String(), "url": repo.URL, "branch": repo.Branch, "subpath": sub,
		"repo_subpath": repo.Subpath,
	}}
	// The repository's git server key pin (backlog 2.41): a run job's repo
	// fetch enforces the pin exactly like a sync job's (the same git
	// server), so the claim carries it the same way.
	if repo.SSHHostKey != "" {
		payload["repo"].(map[string]any)["host_key"] = repo.SSHHostKey
		payload["repo"].(map[string]any)["host_public_key"] = repo.SSHHostPublicKey
	}
	// A pinned run (spec 2026-11-25 A): the worker checks this commit out
	// after its fetch instead of running the branch tip. Only a worker
	// that announced it does so claims the job (ClaimCaps).
	if job.PinnedCommit != "" {
		payload["repo"].(map[string]any)["commit"] = job.PinnedCommit
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("encode repo kind payload: %w", err)
	}
	return string(b), identities, nil
}

// resolveVaultIdentities merges repo and templateVault (spec decision 2)
// and reveals each resulting identity's secret into credentials, the same
// map every other revealed secret rides so the caller's blanket "add every
// entry to the redact list" covers it too (queue_sql.go's buildPayload).
// Nothing to resolve when both sides are empty — the common case — so the
// resolver stays optional until a run actually needs it, the same posture
// SetKeyPins takes for connection_test claims. Two identities may name the
// same credential under different labels; its secret is opened once and
// shared, matching the one entry buildPayload's credential-id-keyed map
// can hold. A credential the resolution names but that cannot be opened
// fails the claim with the label and the credential id, never the
// password.
func (q *SQLQueue) resolveVaultIdentities(ctx context.Context, job Job, repoID uuid.UUID, repoVault, templateVault []VaultIdentity, credentials map[string]string) ([]*workerpb.VaultIdentity, error) {
	if len(repoVault) == 0 && len(templateVault) == 0 {
		return nil, nil
	}
	if q.vaultResolver == nil {
		return nil, fmt.Errorf("repo playbook %s: no vault resolver wired", repoID)
	}
	resolved := q.vaultResolver.ResolveVaultIdentities(repoVault, templateVault)
	identities := make([]*workerpb.VaultIdentity, len(resolved))
	opened := make(map[uuid.UUID]bool, len(resolved))
	for i, id := range resolved {
		identities[i] = &workerpb.VaultIdentity{CredentialId: id.CredentialID.String(), Label: id.Label}
		if opened[id.CredentialID] {
			continue
		}
		secret, err := q.creds.OpenSecret(ctx, job.OrgID, id.CredentialID)
		if err != nil {
			return nil, fmt.Errorf("open vault credential for label %q (%s): %w", id.Label, id.CredentialID, err)
		}
		b, err := json.Marshal(secret)
		if err != nil {
			return nil, fmt.Errorf("encode vault credential for label %q (%s): %w", id.Label, id.CredentialID, err)
		}
		credentials[id.CredentialID.String()] = string(b)
		opened[id.CredentialID] = true
	}
	return identities, nil
}

// claimConnection is the connection JSON one claim ships for a host: the
// rendered Connection (internal/inventory/render) plus the claim-time
// additions — the effective login credential and, aligned with the
// bastions list, each bastion's login credential id.
type claimConnection struct {
	HostID       uuid.UUID   `json:"host_id"`
	CredentialID *uuid.UUID  `json:"credential_id,omitempty"`
	Bastions     []uuid.UUID `json:"bastions,omitempty"`
	// BastionCredentialIDs[i] is the credential bastions[i] logs in with;
	// an empty string when that bastion carries none.
	BastionCredentialIDs []string `json:"bastion_credential_ids,omitempty"`
	BastionSource        string   `json:"bastion_source"`
}

// stringMap decodes an extra_vars jsonb into the wire map: every value
// JSON-encoded, so a string stays a string and an object stays an object.
func stringMap(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("%w: extra vars are not a JSON object", ErrInvalidInput)
	}
	out := make(map[string]string, len(values))
	for k, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("encode extra var %s: %w", k, err)
		}
		out[k] = string(b)
	}
	return out, nil
}

// openKindPayload decrypts a host job's sealed payload into the wire
// kind_payload. The stored form is a JSON string carrying the base64
// ciphertext (see Service.sealPayload); a payload that is not a JSON
// string is passed through as plain kind JSON, which is what kinds
// without secrets store.
func (q *SQLQueue) openKindPayload(job Job) (string, error) {
	if len(job.Payload) == 0 {
		return "", nil
	}
	var sealed string
	if err := json.Unmarshal(job.Payload, &sealed); err != nil {
		return string(job.Payload), nil
	}
	return openSealedPayload(q.box, job)
}

// openSealedPayload decrypts a payload in the sealed-string form
// Service.sealPayload writes (a JSON string carrying the base64
// ciphertext, sealed under JobAAD); any other form is refused.
func openSealedPayload(box Sealer, job Job) (string, error) {
	var sealed string
	if err := json.Unmarshal(job.Payload, &sealed); err != nil {
		return "", fmt.Errorf("%w: job %s payload is not the sealed-string form", ErrInvalidInput, job.ID)
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", fmt.Errorf("decode job payload: %w", err)
	}
	plain, err := box.OpenAAD(raw, JobAAD(job.OrgID, job.ID))
	if err != nil {
		return "", fmt.Errorf("open job payload: %w", err)
	}
	return string(plain), nil
}

// Finish records the terminal status of a run. Idempotent by design: a
// worker that retries ReportResult after an audit failure must not corrupt
// the record, so finishing an already terminal job is a no-op. Only
// running or cancelling jobs accept a finish; a queued or requeued one
// reports ErrNotRunning, so a late report from a worker whose claim the
// reaper took back is visible instead of silently overwriting the fresh
// claim.
//
// Atomic: the terminal status, every finish-path sink (the repository's
// sync state, the connection-test row, the rotation group's finalize) and
// the wipe of the sealed payload run in ONE transaction bound to the job's
// organization (db.WithWriteTx — the sinks' stores join it through the
// ctx). A sink failure or a context cancelled mid-finish rolls all of it
// back and returns the error: the job stays running with its payload, and
// the retried Finish completes everything. Without that, a crash between
// the status write and a sink left a succeeded job whose rotation key was
// never sealed, whose test row was missing or whose one-time login stayed
// at rest — and the retry saw a terminal job and did nothing.
//
// Members of a rotation group serialize on a per-group advisory
// transaction lock taken before the status write: with the status and the
// group's completeness count in one transaction, two members finishing
// concurrently would otherwise each count the other as still running and
// neither would finalize the group.
func (q *SQLQueue) Finish(ctx context.Context, jobID uuid.UUID, status Status, stats map[string]any, errText string) error {
	return q.finish(ctx, nil, jobID, status, stats, errText)
}

// WorkerRef is the enrolled worker a result comes from, as the gRPC layer
// authenticated it (registry id, organization, zone).
type WorkerRef struct {
	ID     uuid.UUID
	OrgID  uuid.UUID
	ZoneID uuid.UUID
}

// ErrNotClaimedByWorker is FinishFor's refusal: the job is unknown, belongs
// to another organization or zone, was never claimed by a worker, or was
// claimed by a different worker (including one whose claim the reaper
// took back). Deliberately one error for all of them, so a worker cannot
// probe which job ids exist elsewhere.
var ErrNotClaimedByWorker = errors.New("job is not claimed by this worker")

// FinishFor is Finish on behalf of an enrolled worker — the only form the
// gRPC result path uses. It acts only on a job whose org_id and zone_id
// are the worker's and whose worker_id is the worker's own (set by
// ClaimFor); anything else returns ErrNotClaimedByWorker without touching
// the row, the sinks or the payload. The binding is checked before the
// transaction and enforced again in the status UPDATE's WHERE clause, so a
// reaper requeue in between cannot slip a stranger's result through. An
// already terminal job the worker itself finished stays the idempotent
// no-op.
func (q *SQLQueue) FinishFor(ctx context.Context, worker WorkerRef, jobID uuid.UUID, status Status, stats map[string]any, errText string) error {
	return q.finish(ctx, &worker, jobID, status, stats, errText)
}

// finish is Finish/FinishFor; worker nil means the manager's own unbound
// finish.
func (q *SQLQueue) finish(ctx context.Context, worker *WorkerRef, jobID uuid.UUID, status Status, stats map[string]any, errText string) error {
	if !status.Terminal() {
		return fmt.Errorf("%w: %q is not a terminal status", ErrInvalidInput, status)
	}
	// org_id, kind and the claiming worker are read before the transaction;
	// the binding is enforced again in the status UPDATE's WHERE clause.
	var orgID, zoneID uuid.UUID
	var kind string
	var claimedBy *uuid.UUID
	if err := q.db.Pool().QueryRow(ctx,
		`SELECT org_id, zone_id, kind, worker_id FROM jobs WHERE id = $1`, jobID,
	).Scan(&orgID, &zoneID, &kind, &claimedBy); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if worker != nil {
				return ErrNotClaimedByWorker
			}
			return ErrNotFound
		}
		return fmt.Errorf("look up job: %w", err)
	}
	if worker != nil && (orgID != worker.OrgID || zoneID != worker.ZoneID || claimedBy == nil || *claimedBy != worker.ID) {
		slog.WarnContext(ctx, "job result refused: job not claimed by the reporting worker",
			"job", jobID, "worker", worker.ID, "worker_org", worker.OrgID)
		return ErrNotClaimedByWorker
	}
	// A sync's variable sources report and playbook texts go to the
	// source sink, never into jobs.stats — whatever the sync's outcome.
	var varSources, texts json.RawMessage
	if Kind(kind) == KindSyncRepo {
		stats, varSources = takeVarSources(ctx, stats)
		stats, texts = takePlaybookTexts(ctx, stats)
	}
	statsJSON := []byte("{}")
	if stats != nil {
		b, err := json.Marshal(stats)
		if err != nil {
			return fmt.Errorf("encode job stats: %w", err)
		}
		statsJSON = b
	}
	// A nil boundWorker matches every row (the manager's own finish).
	var boundWorker *uuid.UUID
	if worker != nil {
		boundWorker = &worker.ID
	}
	_, err := q.terminate(ctx, terminalTransition{
		jobID: jobID, status: status, stats: statsJSON, errText: errText, varSources: varSources, texts: texts,
		from:   []Status{StatusRunning, StatusCancelling},
		worker: boundWorker,
		// Nothing matched: an already terminal job is the idempotent no-op,
		// a re-claimed one refuses the stranger, anything else did not run.
		onMiss: func(ctx context.Context) error {
			var current string
			var nowClaimedBy *uuid.UUID
			if err := q.db.QueryRow(ctx, `SELECT status, worker_id FROM jobs WHERE id = $1`, jobID).Scan(&current, &nowClaimedBy); err != nil {
				return fmt.Errorf("look up job status: %w", err)
			}
			if boundWorker != nil && (nowClaimedBy == nil || *nowClaimedBy != *boundWorker) {
				return ErrNotClaimedByWorker
			}
			if Status(current).Terminal() {
				return nil
			}
			return fmt.Errorf("%w: job is %s", ErrNotRunning, current)
		},
	})
	return err
}

// finishGroupLockKeyPrefix namespaces the per-run-group finish lock within
// hashtext's key space (the same scheme inventory's tree lock uses).
const finishGroupLockKeyPrefix = "job-run-group-finish:"

// sinkGone reports whether a sink failed because the row it records onto
// is gone (the host, repository or credential was deleted while the job
// ran). That is permanent, not retryable: failing the finish for it would
// wedge the job in running forever, so it is logged and skipped.
func sinkGone(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, hosts.ErrNotFound) || errors.Is(err, credentials.ErrNotFound)
}

// NoteCancelRequested records when a cancel was requested — the anchor for
// the reaper's confirmation deadline. In-process by the same reasoning as
// the stream registry: after a manager restart the reaper falls back to
// the job's claimed_at, which can only make the deadline earlier, never
// later.
func (q *SQLQueue) NoteCancelRequested(jobID uuid.UUID, at time.Time) {
	q.cancels.note(jobID, at)
}

// recordTest hands a finished connection_test job's outcome to the optional
// test sink, the connection-test sibling of recordSync, inside Finish's
// transaction. The probe's result travels as the job's final run event
// ("ok" or "failed"), whose payload is the Result JSON — parsed here into
// the sink's narrow arguments. A cancelled test records nothing (it never
// ran); a job without a result event, a malformed one, or a host deleted
// meanwhile is logged and skipped; a database or sink failure rolls the
// finish back.
func (q *SQLQueue) recordTest(ctx context.Context, jobID uuid.UUID, status Status) error {
	if q.test == nil || status == StatusCancelled {
		return nil
	}
	var orgID uuid.UUID
	var kind string
	var hostIDs []uuid.UUID
	if err := q.db.QueryRow(ctx,
		`SELECT org_id, kind, host_ids FROM jobs WHERE id = $1`, jobID,
	).Scan(&orgID, &kind, &hostIDs); err != nil {
		return fmt.Errorf("record test result: look up finished job: %w", err)
	}
	if Kind(kind) != KindConnectionTest {
		return nil
	}
	if len(hostIDs) != 1 {
		slog.ErrorContext(ctx, "record test result: job carries no single host", "job", jobID, "hosts", len(hostIDs))
		return nil
	}
	var at time.Time
	var state string
	var payload json.RawMessage
	if err := q.db.QueryRow(ctx,
		`SELECT at, state, payload FROM job_events WHERE job_id = $1 AND state IN ('ok','failed') ORDER BY seq DESC LIMIT 1`,
		jobID,
	).Scan(&at, &state, &payload); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// The job finished without a result event (the executor's
			// parse/transport error path); there is nothing to record.
			return nil
		}
		return fmt.Errorf("record test result: look up result event: %w", err)
	}
	var res testResultPayload
	if err := json.Unmarshal(payload, &res); err != nil {
		slog.ErrorContext(ctx, "record test result: result event is not a result", "err", err, "job", jobID)
		return nil
	}
	hops, err := res.hopKeys()
	if err != nil {
		slog.ErrorContext(ctx, "record test result: hop keys are not a hop key list", "err", err, "job", jobID)
		return nil
	}
	// The worker chose both the time and the hop list, and the newest-by-at
	// observation decides a bastion's state for every zone that dials it
	// (backlog 7.23): a time is never later than the manager's clock, and a
	// hop counts only when it is on the tested host's own route.
	if now := q.now(); at.After(now) {
		at = now
	}
	if hops, err = q.hopsOnRoute(ctx, orgID, hostIDs[0], hops); err != nil {
		slog.ErrorContext(ctx, "record test result: cannot resolve the host's route, hop keys dropped", "err", err, "job", jobID)
		hops = nil
	}
	if err := q.test.RecordConnectionTest(ctx, orgID, hostIDs[0], at, res.ok(), res.HostKey, res.HostPublicKey, res.HostKeyState, res.Checks, hops); err != nil {
		if sinkGone(err) {
			slog.WarnContext(ctx, "record test result: host no longer exists", "job", jobID)
			return nil
		}
		return fmt.Errorf("record test result: %w", err)
	}
	return nil
}

// hopsOnRoute keeps the hop entries whose bastion is on hostID's rendered
// jump chain — the route connectionTestPayload handed the probe. A host
// that no longer renders a connection keeps none.
func (q *SQLQueue) hopsOnRoute(ctx context.Context, orgID, hostID uuid.UUID, hops []hosts.HopKey) ([]hosts.HopKey, error) {
	if len(hops) == 0 {
		return nil, nil
	}
	inv, err := q.renderer.Snapshot(ctx, orgID, render.Scope{HostIDs: []uuid.UUID{hostID}})
	if err != nil {
		return nil, fmt.Errorf("render route: %w", err)
	}
	onRoute := map[uuid.UUID]bool{}
	for _, c := range inv.Connections {
		if c.HostID == hostID {
			for _, id := range c.Bastions {
				onRoute[id] = true
			}
		}
	}
	out := make([]hosts.HopKey, 0, len(hops))
	for _, hop := range hops {
		if onRoute[hop.BastionID] {
			out = append(out, hop)
		}
	}
	return out, nil
}

// testResultPayload is the manager-side mirror of the worker's probe
// result, parsed from the final event's payload. Its ok() must stay the
// sshprobe.Result.OK formula: reachable, authenticated, passwordless sudo
// and Python present — all four, or the test is not ok (a failed sudo or
// Python still yields ok=false; the checks list carries the details).
type testResultPayload struct {
	Reachable     bool                  `json:"reachable"`
	HostKey       string                `json:"host_key"`
	HostPublicKey string                `json:"host_public_key"`
	HostKeyState  string                `json:"host_key_state"`
	Auth          bool                  `json:"auth"`
	Sudo          bool                  `json:"sudo"`
	Python        bool                  `json:"python"`
	Checks        []hosts.HostTestCheck `json:"checks"`
	// HopKeys is the jump chain's observed host keys (backlog 2.40); the
	// sink validates the entries, so the wire shape travels as-is.
	HopKeys []sshprobe.HopKey `json:"hop_keys,omitempty"`
	Err     string            `json:"err,omitempty"`
}

func (r testResultPayload) ok() bool {
	return r.Reachable && r.Auth && r.Sudo && r.Python
}

// hopKeys converts the probe's per-hop entries into the sink's shape: the
// bastion id must parse (anything else is a malformed result and the whole
// list is rejected rather than half-stored). sshprobe.HopKey carries the
// same fields in the same JSON spellings; the wire type differs only in
// the id's string form.
func (r testResultPayload) hopKeys() ([]hosts.HopKey, error) {
	if len(r.HopKeys) == 0 {
		return nil, nil
	}
	out := make([]hosts.HopKey, 0, len(r.HopKeys))
	for _, hop := range r.HopKeys {
		id, err := uuid.Parse(hop.BastionID)
		if err != nil {
			return nil, fmt.Errorf("hop entry %q: %w", hop.BastionID, err)
		}
		out = append(out, hosts.HopKey{
			BastionID: id, Fingerprint: hop.Fingerprint, PublicKey: hop.PublicKey, State: hop.State,
		})
	}
	return out, nil
}
