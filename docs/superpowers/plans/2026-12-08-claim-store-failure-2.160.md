# A database failure while a claimed job is built requeues it (backlog 2.160) — implementation plan

**Goal:** a claimed job whose payload build (or a sync job's `recordSyncedRef`, or a run's claim guard) fails because of the database goes back to `queued`, keeps its sealed payload and runs no sink, so a later claim builds it. A job that keeps meeting a database failure ends as `error` once it has used up `PULSIX_JOB_MAX_ATTEMPTS` claims, with a message that says so. A payload that cannot be built (a missing template, a deleted credential, a changed host key, an invalid dry run) still fails at once, as today.

**Architecture:**
- `internal/jobs/claim_requeue.go` (new): `isStoreFailure(err)` classifies an error chain as a database failure; `(*SQLQueue).settleUnbuilt(ctx, job, step, cause)` is the one place a claim that could not be completed ends: requeue (store failure, attempts left), fail with the exhausted message (store failure, no attempts left), or `failJob` (anything else). The requeue runs in its own org-bound write transaction: `RequeueUnbuiltJob` (new sqlc query) guarded by `status = 'running' AND attempts = <the claim's attempt>`, plus `revokeEnrollTokens` for a run, like the reaper's requeue.
- `queue_sql.go` `claim` and `claim_withdrawn.go` `guardClaim` call `settleUnbuilt` instead of `failJob` on their error paths.
- `SQLQueue.SetMaxAttempts(n)` (default `DefaultMaxAttempts`), wired in `internal/app` from `cfg.JobMaxAttempts`, the knob the reaper and the revocation requeue already use.

**Spec:** `docs/BACKLOG.md` row 2.160.

## Global Constraints
- No migration: the retry count is the existing `jobs.attempts` (each claim counts one).
- No protocol change: a worker never sees a requeued claim (the claim answers empty, as for a failed one).
- The error text names no secret (the builders never put secret material into an error).

## Rulings
- **R1 The retry count is `jobs.attempts`, bounded by `PULSIX_JOB_MAX_ATTEMPTS`** — `attempts` already counts claims, and the reaper and the revocation requeue already stop at that limit; a job gets at most that many claims, whatever ended each — cost if wrong: a separate build-retry budget would need a column (additive) and a second setting.
- **R2 A store failure is recognised by its error class at the claim, not by a sentinel from each builder** — the builders reach about ten ports in other packages; tagging every database error at every call site would miss some and turn the safe default around. The class check keeps it: an error it does not recognise fails the job as today. Recognised: `context.Canceled`/`DeadlineExceeded`, `pgconn.Timeout`, `pgconn.SafeToRetry`, `pgconn.ErrConnClosed`, `*pgconn.ConnectError`, `net.Error`, `io.EOF`/`io.ErrUnexpectedEOF` inside a driver error (a JSON decoder's end of input is an unbuildable payload), and a `*pgconn.PgError` of class 08 (connection), 40 (rollback: serialization, deadlock), 53 (resources), 57 (operator intervention, admin shutdown, cancel) or 58 (system). Another SQLSTATE (a constraint, a permission) is not transient and fails at once — cost if wrong: a port that drops the error chain (`%v`) makes its database failure permanent, as today; the sweeps (Review Focus) find such a port.
- **R3 A claim whose call ended writes nothing** (revised in fix round 2; first a detached settle context) — the ended call is no database failure (counting it would spend an attempt and, on the last one, blame the database), and a write after it can outlive a manager's shutdown; the job stays claimed, its payload never left the manager, and the reaper requeues it once the claim is stale — cost if wrong: a worker that hangs up mid-build waits for the reaper (60 s), as before this item.
- **R4 The requeue keeps `error` as it is and logs the cause** — a queued run with a red error box reads like a failure; a requeue that reaches the user is the exhausted error — cost if wrong: an operator sees the cause only in the manager log until the job is exhausted.
- **R5 The requeue keeps the sealed payload and runs no sink** — it is not a terminal transition: a bootstrap's one-time login and a rotation's pending key must survive for the retry, and the rotation group, the run group report, the connection-test record and the sync state wait for the job's real end — cost if wrong: none; the reaper's requeue already does the same.
- **R6 The requeue only applies to the claim that failed** (`status = 'running' AND attempts = <claim's attempt>`) — a job a revocation, the reaper or a cancel moved meanwhile is left to them; the claim answers empty — cost if wrong: a cancelled job waits for the reaper's cancel deadline, as with `failJob` today.
- **R7 The run claim guard is covered too** — its non-withdrawn error (`claim refused: …`) failed a run for good on a database failure of the run request read, the same bug one step earlier — cost if wrong: none beyond the scope.
- **R9 No backoff between requeues** — jobs have no not-before column the claim honours, and one would need a migration; the limit is written in row 2.160 and a backoff is idea row 2.164 — cost if wrong: a partial degradation longer than the attempts' poll intervals (about 6 s at the defaults) still ends the job.
- **R10 The e2e deadlock (fix round 2) is fixed in the e2e harness** — a scenario's own database handle is opened before the stack (`openBeforeStack`), so testdb's truncate runs after the manager closed; no retry in `truncateAll`, which would hide the next live writer — cost if wrong: none for production.
- **R8 No `docs/upgrades.md` change** — no stored-data or protocol change.

## Review Focus
- A store failure requeues: status `queued`, worker and claim times cleared, attempts kept, payload kept, `error` untouched; the next claim builds it (`TestClaimRequeuesAJobWhoseBuildMetAStoreFailure`).
- A persistent store failure ends the job once its attempts are used up, with the exhausted message (`TestClaimFailsAJobWhoseBuildKeepsMeetingAStoreFailure`).
- An unbuildable payload still fails at once (`TestClaimStillFailsAnUnbuildableJobAtOnce`).
- A worker hanging up mid-build leaves the job to the reaper and writes nothing (`TestClaimLeavesAJobToTheReaperWhenTheCallerHangsUp`).
- The guard's store failure requeues (`TestClaimGuardStoreFailureRequeues`).
- Every statement of a sync claim failed in turn never errors the job (`TestSyncClaimSurvivesADatabaseFailureAtEveryStep`); the batch 5 sweeps now also check that every job succeeded.
- A late requeue leaves a job cancelled or re-claimed by another worker meanwhile (`TestClaimRequeueLeavesAJobThatMovedOn`); a run's requeue revokes its enrollment tokens (`TestClaimGuardStoreFailureRequeues`); a claim whose call ended writes nothing (`TestClaimLeavesAJobToTheReaperWhenTheCallerHangsUp`, `TestClaimGuardRefusalAfterTheCallerHungUpIsLeftToTheReaper`).
- Classification table (`TestIsStoreFailure`); a run override payload that does not decode is no database failure (`TestRunOverridesThatDoNotDecodeAreNoStoreFailure`).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.160`.
2. Tests first: `internal/jobs/claim_requeue_test.go` (package `jobs`, classifier), `internal/jobs/claim_requeue_store_test.go` (integration), `internal/jobs/rotation_sweep_test.go` (stronger check). Then `internal/db/queries/jobs.sql` (`RequeueUnbuiltJob`, `make sqlc`), `internal/jobs/claim_requeue.go`, `queue_sql.go`, `claim_withdrawn.go`, `internal/app/app.go`, `internal/config/config.go` (comment). Commit `fix(jobs): a database failure while a claim is built requeues the job`.
3. Backlog 2.160 done. Commit `docs: backlog 2.160 done`.
