# A requeue after a database failure at claim backs off (backlog 2.164) — implementation plan

**Goal:** a job that 2.160 requeues because its claim met a database failure waits a growing delay before a claim takes it again, so the default `PULSIX_JOB_MAX_ATTEMPTS` of 3 rides out about a minute and a half of database trouble instead of about 6 s. Read-only transactions (25006, a failover onto a demoted node) and lock timeouts (55P03) count as such failures. A claim's own failure and the guard's refusals only touch the job while it is still on that claim's attempt.

**Architecture:**
- Migration `00170_job_requeue_backoff.sql`: `jobs.not_before timestamptz NULL` (catalog only, nothing backfilled).
- `ClaimJob` takes the manager's clock (`@now`, `q.now()`), skips a job whose `not_before` is after it, and clears `not_before` on the job it claims. `RequeueUnbuiltJob` writes `not_before = @not_before` (`q.now()` plus `requeueDelay(attempt)`).
- `internal/jobs/claim_requeue.go`: `requeueDelay`, the two SQLSTATEs in `isStoreFailure`, `failJob` bound to the claim's attempt.
- `internal/jobs/terminal.go`: `terminalTransition.attempt` (0: unbound) adds `attempts = <attempt>` to the status write.

**Spec:** `docs/BACKLOG.md` row 2.164 (parts 1 and 2; part 3 moves to idea row 2.166).

## Global Constraints
- Migration additive; an older manager must keep working on the new schema during a rolling upgrade (`docs/upgrades.md`).
- No protocol change, no API change.
- Times compared with the manager's injected clock only (2.163, 2.165): no `now()` on either side of the `not_before` compare.

## Rulings
- **R1 Delay = 30 s × 2^(attempt−1), capped at 5 min** (attempt = the claim that failed: 30 s, 1 min, 2 min, 4 min, then 5 min). With the default 3 attempts a job waits 30 s + 60 s, so a database outage of up to about 90 s after the first failed claim (plus up to one worker poll, 3 s, per retry) still ends with the job built; 5 attempts cover 7.5 min, 10 about 32 min. This holds only while the requeue itself can be written; when its write fails too, the job stays claimed and the reaper requeues it after 60 s without a backoff (fix round 1, M2). The row's 5 s base covers only 15 s at the defaults, less than a typical failover — cost if wrong: a one-off deadlock or serialization failure delays its job by 30 s, which a play that runs for minutes absorbs; the constants are one line.
- **R2 Fixed constants, no new setting** — `PULSIX_JOB_MAX_ATTEMPTS` already stretches the covered window — cost if wrong: an operator who wants a longer window raises the attempts.
- **R3 The manager's clock on both sides** — the requeue writes `q.now() + delay`, the claim compares with `q.now()` passed as a parameter; the database's `now()` is never involved (2.163 pattern) — cost if wrong: two managers with skewed clocks shift a backoff by their skew (multi-instance managers are v0.6).
- **R4 The claim clears `not_before`** — the column only ever means a pending backoff, so a later reaper or revocation requeue cannot inherit a stale one — cost if wrong: none.
- **R5 Only the 2.160 requeue backs off** — the reaper's requeue already waits out the 60 s staleness, and a revocation requeue is no database failure; both keep requeueing for an immediate claim — cost if wrong: none beyond today's behaviour.
- **R6 No new index** — `jobs_claim_idx (status, zone_id, created_at) WHERE status = 'queued'` still drives the claim's scan; `not_before` is a filter on the rows it yields, and only jobs that met a database failure carry one — cost if wrong: a zone whose head holds many backed-off jobs scans past them (pinned by `TestClaimJobUsesTheClaimIndexUnderAGenericPlan`).
- **R7 25006 and 55P03 by exact code** — not the whole classes 25 (invalid transaction state) and 55 (object not in prerequisite state), whose other codes are bugs, not weather — cost if wrong: another transient code still fails a job at once, as today.
- **R8 Attempt binding in the status write, not in a precondition** — `attempts = $n` in the same UPDATE that writes the status is atomic; a precondition read would race the re-claim. Bound: the claim's `failJob` (unbuildable and exhausted), `failGuarded` and `failWithdrawn`. A miss writes nothing and the claim answers empty, as the 2.160 requeue does — cost if wrong: none; whoever moved the job owns it.
- **R9 Part 3 (the withdrawn-at-claim flag) is not done here** — telling "never shipped" from "may have run" needs a mark written by every claim that ships a payload (a write on the claim's hot path), five outcome queries and a backfill; and an older manager during the upgrade ships without writing the mark, so the new rule would count its shipped run as withdrawn and a re-approval would run the play a second time. That is not small; it moves to idea row 2.166 — cost if wrong: the narrow 2.164 (3) window stays (a re-approval does not re-run that zone).
- **R10 No API field** — a backed-off job reads `queued` as before; the manager log's warning names the delay and the time — cost if wrong: an operator sees the wait only in the log.
- **R12 The claim stamps `claimed_at`/`started_at` from the manager's clock** (fix round 1) — the reaper's staleness cutoff and the cancel deadline's fallback come from that clock; `q.now()` truncated to µs, the 2.163 pattern — cost if wrong: none; a sync's fetch order (`COALESCE(claimed_at, created_at)`) mixes clocks only for a sync never claimed, which records no sources.
- **R11 Skew** — sqlc lists columns, so an older manager reads and writes `jobs` as before; it claims a backed-off job at once and requeues without a delay (today's behaviour). No stop of every manager needed. Documented in `docs/upgrades.md`.

## Review Focus
- The requeue writes the delay and the claim waits it out, on the manager's clock skewed an hour either way from the database's: `TestClaimRequeueWaitsOutItsBackoff`.
- The delay curve and its cap: `TestRequeueDelay`.
- 25006 and 55P03 requeue; 25001 does not: `TestIsStoreFailure`.
- A late failure of a claim whose job moved on (re-claimed by another worker) leaves it alone, for the payload build's unbuildable and exhausted failures and for the guard's refusals: `TestClaimFailureLeavesAJobThatMovedOn`.
- The claim still uses `jobs_claim_idx`: `TestClaimJobUsesTheClaimIndexUnderAGenericPlan`.
- The backup carries the column: `internal/backup` fixture.

## Tasks
1. This plan. Commit `docs: plan for backlog 2.164`.
2. Backoff: tests first (`claim_requeue_test.go` delay table and SQLSTATEs, `claim_requeue_store_test.go` backoff and clock, existing requeue tests and the 2.160 sweeps advance an offset clock, `claim_plan_test.go`), then migration 00170, `jobs.sql` (`ClaimJob`, `RequeueUnbuiltJob`), `make sqlc`, `claim_requeue.go`, `queue_sql.go`, backup fixture. Commit `fix(jobs): a requeue after a database failure at claim backs off`.
3. Attempt binding: `TestClaimFailureLeavesAJobThatMovedOn` first, then `terminal.go`, `queue_sql.go` `failJob`, `claim_withdrawn.go`. Commit `fix(jobs): a claim's own failure is bound to its attempt`.
4. `docs/upgrades.md`, backlog 2.164 done, idea row 2.166. Commit `docs: backlog 2.164 done`.
5. Fix round 1: `TestReaperStalenessFollowsTheManagerClock` and `TestSyncRecordIsBoundToItsAttempt` first; then `ClaimJob` stamps from `@now`, `recordSyncedRef` takes `attempts = $3`; the 55P03 comment; the covered window, 2.166's likeliest trigger and the skew notes in the docs.
