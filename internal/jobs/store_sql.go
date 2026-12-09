package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore implements Store with sqlc queries on *db.DB, so every statement
// runs inside the request's organization scope — the same seam as
// hosts.SQLStore. The db handle is kept for the one multi-statement
// operation the queue needs (CreateJobGroup's single transaction).
type SQLStore struct {
	q *gen.Queries
	d *db.DB
}

// NewSQLStore builds the store on d itself, never on its raw pool.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{q: gen.New(d), d: d} }

// GetOrgJobSettings implements the jobSettingsStore capability (backlog
// 2.44): the organization's stored settings; ok false when none are
// stored, which the service turns into the defaults.
func (s *SQLStore) GetOrgJobSettings(ctx context.Context, orgID uuid.UUID) (OrgJobSettings, bool, error) {
	require, err := s.q.GetOrgJobSettings(ctx, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrgJobSettings{}, false, nil
	}
	if err != nil {
		return OrgJobSettings{}, false, fmt.Errorf("get org job settings: %w", err)
	}
	return OrgJobSettings{JobsRequirePinnedHosts: require}, true, nil
}

// PutOrgJobSettings implements the jobSettingsStore capability.
func (s *SQLStore) PutOrgJobSettings(ctx context.Context, orgID uuid.UUID, st OrgJobSettings) error {
	if _, err := s.q.UpsertOrgJobSettings(ctx, gen.UpsertOrgJobSettingsParams{OrgID: orgID, JobsRequirePinnedHosts: st.JobsRequirePinnedHosts}); err != nil {
		return fmt.Errorf("store org job settings: %w", err)
	}
	return nil
}

// CreateJobGroup inserts every job of one enqueue group inside a single
// transaction: all rows commit together or nothing does — a rotation
// enqueue that fails halfway must never leave an orphaned partial group
// behind (whose rotate_key jobs could run and finalize on their own).
// payloads maps job id to the already-sealed stored form (nil for jobs
// without one). The org scope is bound explicitly, so the inserts pass the
// org_isolation policy the same way every org-scoped write does.
func (s *SQLStore) CreateJobGroup(ctx context.Context, orgID uuid.UUID, jobs []Job, payloads map[uuid.UUID]json.RawMessage) error {
	return s.d.WithOrg(ctx, orgID, func(tx pgx.Tx) error {
		return insertJobs(ctx, gen.New(tx), jobs, payloads)
	})
}

// CreateRotationGroup is CreateJobGroup for a credential's rotation group,
// exclusive per credential: under a per-credential advisory transaction
// lock it refuses with ErrRotationInProgress while any job of an earlier
// rotation group of the same credential is not terminal, and inserts the
// group otherwise — two concurrent Rotate calls cannot both pass the check.
// The group's revocation-targets snapshot (backlog 2.46) rides the same
// transaction: the revoke_key phase reads its targets from it, never from
// the live references, so a target that stopped referencing the credential
// mid-rotation is still revoked.
func (s *SQLStore) CreateRotationGroup(ctx context.Context, orgID, credentialID, groupID uuid.UUID, targets json.RawMessage, jobs []Job, payloads map[uuid.UUID]json.RawMessage) error {
	return s.d.WithOrg(ctx, orgID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, rotationLockKeyPrefix+credentialID.String()); err != nil {
			return fmt.Errorf("lock credential rotation: %w", err)
		}
		q := gen.New(tx)
		active, err := q.CountActiveRotationJobs(ctx, gen.CountActiveRotationJobsParams{
			OrgID: orgID, RotationCredentialID: pgtype.UUID{Bytes: credentialID, Valid: true},
		})
		if err != nil {
			return fmt.Errorf("check active rotation: %w", err)
		}
		if active > 0 {
			return ErrRotationInProgress
		}
		if err := q.CreateRotationGroupTargets(ctx, gen.CreateRotationGroupTargetsParams{
			ID: groupID, OrgID: orgID, CredentialID: credentialID, Targets: []byte(targets),
		}); err != nil {
			return fmt.Errorf("snapshot rotation targets: %w", err)
		}
		return insertJobs(ctx, q, jobs, payloads)
	})
}

// rotationLockKeyPrefix namespaces the per-credential rotation lock within
// hashtext's key space.
const rotationLockKeyPrefix = "credential-rotation:"

// insertJobs inserts jobs through q (a transaction's queries).
func insertJobs(ctx context.Context, q *gen.Queries, jobs []Job, payloads map[uuid.UUID]json.RawMessage) error {
	for _, j := range jobs {
		if err := checkTrigger(j); err != nil {
			return err
		}
		if _, err := q.CreateJob(ctx, createJobParams(j, payloads[j.ID])); err != nil {
			return fmt.Errorf("create job %s: %w", j.ID, err)
		}
	}
	return nil
}

// checkTrigger refuses a job with no trigger (backlog 2.68, T4).
// createJobParams used to substitute "manual" for an empty one, for the
// benefit of integration-test fixtures that did not set it — but a
// trigger is how a run is ATTRIBUTED, and quietly calling an unattributed
// job manual writes a claim about who started it into the run list and
// the audit trail. A caller that forgets one is a bug in this package,
// and this says so where it happens rather than letting the database
// answer with the name of a check constraint.
func checkTrigger(j Job) error {
	if j.Trigger == "" {
		return fmt.Errorf("%w: job %s has no trigger", ErrInvalidInput, j.ID)
	}
	return nil
}

// createJobParams maps a job and its stored payload onto the insert.
// Callers check the trigger first; see checkTrigger.
func createJobParams(j Job, payload json.RawMessage) gen.CreateJobParams {
	hostIDs := j.HostIDs
	if hostIDs == nil {
		// host_ids is NOT NULL DEFAULT '{}' — an explicit empty array, not
		// NULL, keeps the column's contract.
		hostIDs = []uuid.UUID{}
	}
	return gen.CreateJobParams{
		ID: j.ID, OrgID: j.OrgID, ZoneID: j.ZoneID, Kind: string(j.Kind),
		TemplateID: db.NullUUID(j.TemplateID), HostIds: hostIDs, Status: string(j.Status),
		RunGroupID: j.RunGroupID, Trigger: j.Trigger, ActorID: db.NullUUID(j.ActorID),
		Payload:   payload,
		DependsOn: db.NullUUID(j.DependsOn), RotationCredentialID: db.NullUUID(j.RotationCredentialID),
		TriggerRef: db.NullUUID(j.TriggerRef), HostsExcluded: int32(j.HostsExcluded), //nolint:gosec // a host count, bounded by the scope
		CheckMode: j.CheckMode, DryRun: encodeDryRun(j.DryRun), PinnedCommit: nullText(j.PinnedCommit),
		PinnedRepoID: db.NullUUID(j.PinnedRepoID), EnrollHostIds: j.EnrollHostIDs, KeepOverrides: j.KeepOverrides,
		OverridesKeptCap: db.NullTime(j.OverridesKeptCap), OverridesSourceRef: db.NullUUID(j.OverridesSourceRef),
	}
}

// nullText stores an empty string as NULL.
func nullText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *SQLStore) CreateJob(ctx context.Context, j Job, payload json.RawMessage) error {
	if err := checkTrigger(j); err != nil {
		return err
	}
	if _, err := s.q.CreateJob(ctx, createJobParams(j, payload)); err != nil {
		return fmt.Errorf("create job: %w", err)
	}
	return nil
}

// ReserveRunGroup implements the Store capability backing
// RunRequest.IdempotencyKey (migration 00067, backlog 2.60): see
// ReserveRunGroup's own doc comment in jobs.sql for how the ON CONFLICT
// round trip tells a fresh claim from a replay in one statement.
func (s *SQLStore) ReserveRunGroup(ctx context.Context, orgID uuid.UUID, idempotencyKey string, candidate uuid.UUID) (uuid.UUID, bool, error) {
	row, err := s.q.ReserveRunGroup(ctx, gen.ReserveRunGroupParams{OrgID: orgID, IdempotencyKey: idempotencyKey, RunGroupID: candidate})
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("reserve run group: %w", err)
	}
	return row.RunGroupID, row.Reserved, nil
}

// StartedRunGroup implements Store.
func (s *SQLStore) StartedRunGroup(ctx context.Context, orgID uuid.UUID, idempotencyKey string) (*uuid.UUID, error) {
	group, err := s.q.StartedRunGroupForKey(ctx, gen.StartedRunGroupForKeyParams{OrgID: orgID, IdempotencyKey: idempotencyKey})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read started run group: %w", err)
	}
	return &group, nil
}

func (s *SQLStore) GetJob(ctx context.Context, orgID, id uuid.UUID) (Job, error) {
	row, err := s.q.GetJob(ctx, gen.GetJobParams{OrgID: orgID, ID: id})
	if err != nil {
		return Job{}, mapErr("get job", err)
	}
	return toJobDetail(row), nil
}

func (s *SQLStore) CancelJob(ctx context.Context, orgID, id uuid.UUID) (Status, error) {
	status, err := s.q.CancelJob(ctx, gen.CancelJobParams{OrgID: orgID, ID: id})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// After the caller's own GetJob this means the job left the
			// cancellable set in between (or was deleted): either way
			// there is nothing to cancel.
			return "", ErrNotRunning
		}
		return "", fmt.Errorf("cancel job: %w", err)
	}
	return Status(status), nil
}

func (s *SQLStore) ListJobEvents(ctx context.Context, orgID, jobID uuid.UUID, since time.Time, f EventFilter) ([]Event, error) {
	p := gen.ListJobEventsParams{
		OrgID: orgID, JobID: jobID, After: f.After, Since: since,
		TaskLike: likeArg(f.Task, "%", "%"),
		RoleLike: likeArg(f.Role, "", " : %"),
		MaxRows:  int32(min(max(f.Limit, 1), MaxEventLimit)), //nolint:gosec // clamped to 1..MaxEventLimit
	}
	if f.Host != "" {
		p.Host = &f.Host
	}
	if len(f.States) > 0 {
		p.States = f.States
	}
	rows, err := s.q.ListJobEvents(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("list job events: %w", err)
	}
	out := make([]Event, len(rows))
	for i, r := range rows {
		out[i] = Event{Seq: uint64(r.Seq), Attempt: int(r.Attempt), Host: r.Host, Task: r.Task, State: r.State, Payload: json.RawMessage(r.Payload), At: r.At}
	}
	return out, nil
}

func (s *SQLStore) RecordSyncResult(ctx context.Context, orgID, repoID uuid.UUID, at time.Time, errText, hostKey, hostPublicKey string) error {
	n, err := s.q.UpdateRepoSyncState(ctx, gen.UpdateRepoSyncStateParams{
		OrgID: orgID, ID: repoID,
		LastSync:      pgtype.Timestamptz{Time: at, Valid: true},
		LastSyncError: syncErrorPtr(errText),
	})
	if err != nil {
		return fmt.Errorf("record sync result: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	// The TOFU pin completion (backlog 2.41): the observed key pins the
	// repository only while it is unpinned (the query's WHERE clause). Zero
	// rows here means the repository was unpinned meanwhile or is already
	// pinned with another key — both leave the pin exactly as it is.
	if hostKey != "" && hostPublicKey != "" {
		if _, err := s.q.PinRepoHostKey(ctx, gen.PinRepoHostKeyParams{
			OrgID: orgID, ID: repoID, HostKey: &hostKey, PublicKey: &hostPublicKey,
		}); err != nil {
			return fmt.Errorf("pin repo host key: %w", err)
		}
	}
	return nil
}

// syncErrorPtr maps an empty failure text (a succeeded sync) onto NULL, so
// a success clears the previous error rather than storing "".
func syncErrorPtr(errText string) *string {
	if errText == "" {
		return nil
	}
	return &errText
}

func (s *SQLStore) HasActiveTemplateJob(ctx context.Context, orgID, templateID uuid.UUID) (bool, error) {
	ok, err := s.q.HasActiveTemplateJob(ctx, gen.HasActiveTemplateJobParams{OrgID: orgID, TemplateID: pgtype.UUID{Bytes: templateID, Valid: true}})
	if err != nil {
		return false, fmt.Errorf("check active template job: %w", err)
	}
	return ok, nil
}

// CreateSyncJobOnce implements Store: under a per-repository advisory
// transaction lock, the oldest queued sync of the repository is returned
// when there is one, and j is inserted otherwise, so a repository has at
// most one queued sync.
func (s *SQLStore) CreateSyncJobOnce(ctx context.Context, j Job, payload json.RawMessage, repoID uuid.UUID) (Job, bool, error) {
	if err := checkTrigger(j); err != nil {
		return Job{}, false, err
	}
	out, existing := j, false
	err := s.d.WithOrg(ctx, j.OrgID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, repoSyncLockKeyPrefix+repoID.String()); err != nil {
			return fmt.Errorf("lock repository sync: %w", err)
		}
		q := gen.New(tx)
		id, err := q.QueuedRepoSyncJob(ctx, gen.QueuedRepoSyncJobParams{OrgID: j.OrgID, RepoID: repoID.String()})
		switch {
		case err == nil:
			row, err := q.GetJob(ctx, gen.GetJobParams{OrgID: j.OrgID, ID: id})
			if err != nil {
				return mapErr("read the repository's queued sync job", err)
			}
			out, existing = toJobDetail(row), true
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("look up the repository's sync: %w", err)
		}
		if _, err := q.CreateJob(ctx, createJobParams(j, payload)); err != nil {
			return fmt.Errorf("create job: %w", err)
		}
		return nil
	})
	if err != nil {
		return Job{}, false, err
	}
	return out, existing, nil
}

// repoSyncLockKeyPrefix namespaces the per-repository sync lock within
// hashtext's key space.
const repoSyncLockKeyPrefix = "repo-sync:"

func (s *SQLStore) HasActiveRepoSync(ctx context.Context, orgID, repoID uuid.UUID) (bool, error) {
	ok, err := s.q.HasActiveRepoSync(ctx, gen.HasActiveRepoSyncParams{OrgID: orgID, RepoID: repoID.String()})
	if err != nil {
		return false, fmt.Errorf("check active repo sync: %w", err)
	}
	return ok, nil
}

// groupSummaryQuery aggregates run groups; raw SQL because the
// aggregates' NULLs (a group that never started) scan into pointers. A job
// withdrawn at claim ($3, claim_withdrawn.go) is left out like the finish
// report leaves it out, so a group of only such jobs has no summary.
var groupSummaryQuery = `
SELECT run_group_id,
  (array_agg(id ORDER BY created_at, id))[1],
  count(*),
  count(*) FILTER (WHERE status IN ('succeeded', 'failed', 'cancelled', 'error')),
  count(*) FILTER (WHERE status IN ('queued', 'claimed')),
  count(*) FILTER (WHERE status IN ('failed', 'error')),
  count(*) FILTER (WHERE status = 'cancelled'),
  min(started_at), max(finished_at)
FROM jobs
WHERE org_id = $1 AND kind = 'run' AND run_group_id = ANY($2::uuid[]) AND NOT ` + withdrawnAtClaimSQL(3) + `
GROUP BY run_group_id`

func (s *SQLStore) GroupSummaries(ctx context.Context, orgID uuid.UUID, groupIDs []uuid.UUID) (map[uuid.UUID]GroupSummary, error) {
	rows, err := s.d.Query(ctx, groupSummaryQuery, orgID, groupIDs, WithdrawnAtClaimError)
	if err != nil {
		return nil, fmt.Errorf("summarise run groups: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]GroupSummary{}
	for rows.Next() {
		var g GroupSummary
		var total, terminal, waiting, failed, cancelled int
		if err := rows.Scan(&g.GroupID, &g.FirstJobID, &total, &terminal, &waiting, &failed, &cancelled, &g.StartedAt, &g.FinishedAt); err != nil {
			return nil, fmt.Errorf("summarise run groups: %w", err)
		}
		switch {
		case waiting == total:
			g.Status = StatusQueued
		case terminal < total:
			g.Status = StatusRunning
		case failed > 0:
			g.Status = StatusFailed
		case cancelled > 0:
			g.Status = StatusCancelled
		default:
			g.Status = StatusSucceeded
		}
		out[g.GroupID] = g
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("summarise run groups: %w", err)
	}
	return out, nil
}
