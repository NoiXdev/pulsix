# A sync waiter that removes the finish's savepoint no longer wedges the sync (backlog 2.156) — implementation plan

**Goal:** a sync's terminal transition commits whatever its waiter does to the waiter's savepoint, as `tellSyncWaiters`' comment promises: a failing waiter never keeps the sync from finishing.

**Architecture:** the waiter step in `SQLQueue.tellSyncWaiters` (`internal/jobs/sync_waiters.go`) gets a second, outer savepoint, `sync_waiters_guard`, opened in the same statement as `sync_waiters`. The queue ends the step on the guard, never on the waiter's own savepoint: success releases the guard (which releases `sync_waiters` with it, if the waiter left it); a failed waiter, a panic, or a release that fails because the transaction is aborted rolls back to the guard and then releases it. Postgres' `RELEASE` and `ROLLBACK TO` act on the named savepoint and the ones opened after it, never on an earlier one, so a waiter that releases or rolls back `sync_waiters` (or a pgx nested savepoint of its own) cannot reach the guard. No migration, no protocol change, no change outside `internal/jobs`.

**Spec:** `docs/BACKLOG.md` row 2.156, pinned by `TestSyncFinishWithABrokenWaiterSavepointPinsABug` (`internal/jobs/sync_once_test.go`).

## Global Constraints
- Run requests still move inside the finish's transaction (the `SyncWaiters` and `SyncFinished` doc comments); a failed waiter step is logged and left to the run requests' sweep, as today.
- Same number of round trips per sync finish as today (open, end).
- `reportRunGroup`'s `run_group_sink` savepoint has the same shape and is not changed here (one item, one fix; see the report's concerns).

## Rulings
- **R1 The scenario is not reachable through today's waiter; the fix is defence.** `runrequests.Service.SyncFinished` runs one `SELECT` (`ListWaitingRunRequestsForSync`) and one `UPDATE` per request (`EndRunRequestWait`) through the bound transaction; nothing in it opens, releases or rolls back a savepoint or ends the transaction, and a failing statement only aborts the transaction, which `ROLLBACK TO SAVEPOINT` already recovers. Only a misbehaving (future or test) waiter that releases `sync_waiters`, or one that swallows a failed statement and answers success, reaches it — cost if wrong: none; the defence covers it either way.
- **R2 In-transaction recovery through an outer guard savepoint, not an after-commit hook or an outbox.** Alternatives: (a) after-commit call of the waiter: drops the documented guarantee that the requests move with the job's terminal state, and a manager that dies between commit and call leaves them to the 10 s sweep; (b) an outbox row: a new table, migration and backup fixture for a defence against a waiter that does not exist; (c) on a failed release, roll the whole transaction back and redo the transition without the waiter: restructures `terminate` and repeats every sink. The guard is four lines and keeps every guarantee — cost if wrong: one more savepoint per sync finish (no extra round trip, the two `SAVEPOINT`s go in one simple-protocol statement).
- **R3 A waiter that answers success keeps its writes, even when it released `sync_waiters` itself** (releasing the guard releases what it opened after); only a failed end of the step rolls them back — success means its writes are what it wanted — cost if wrong: a waiter that releases its savepoint and answers success with half its work done keeps that half; the sweep is idempotent (`EndWait` only moves a waiting request), so it moves the rest.
- **R4 A waiter that answers success over an aborted transaction counts as failed:** the guard's release fails, the queue rolls back to the guard and logs — today this also wedged the finish. Its writes are gone; the sweep moves the requests — cost if wrong: none beyond the sweep's delay.
- **R5 Limit: a waiter that releases the guard by name, or ends the transaction, is not recovered;** the finish fails as before and a retry fails the same way. No savepoint scheme survives a callee that names it or commits; the guard's name is internal to the queue — cost if wrong: a deliberately hostile waiter in our own process, which is not a threat this guards against. Pinned by `TestSyncFinishCannotRecoverAWaiterThatReleasesTheGuard`.
- **R6 No `docs/upgrades.md` change** — nothing stored, no protocol, nothing that differs across versions.

## Review Focus
- A waiter that releases `sync_waiters` and answers success or an error: the sync finishes, the success keeps its writes, the error does not (`TestSyncFinishSurvivesAWaiterThatRemovesItsSavepoint`).
- The normal paths stay: success keeps a waiter's writes, an error undoes them, a swallowed failed statement no longer wedges the finish (`TestSyncFinishKeepsAWaitersWritesOnlyWhenItSucceeds`); a panic still finishes (`TestSyncFinishSurvivesAPanickingWaiter`), and the existing failing and broken-statement cases in `TestSyncFinishMovesItsWaiters`.
- The limit (R5) fails the finish rather than committing a half state (`TestSyncFinishCannotRecoverAWaiterThatReleasesTheGuard`).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.156`.
2. Tests first in `internal/jobs/sync_once_test.go`: `misbehavingWaiters` gains `release` (a savepoint name), `swallow` (a failed statement it ignores) and `mark` (a write to the job's `error` column, checked after the finish); flip and rename the pinning test; add the two tests above; watch them fail. Then `internal/jobs/sync_waiters.go`: the guard, the end on the guard, the doc comment. Commit `fix(jobs): a sync waiter that removes its savepoint no longer keeps the sync from finishing`.
3. Backlog row 2.156 to done, `User docs: none (no user-visible change)`. Commit `docs: backlog 2.156 done`.
