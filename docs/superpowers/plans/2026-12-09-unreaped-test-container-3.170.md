# The test database stays reaped when the session's reaper shuts down (backlog 3.170) — implementation plan

**Goal:** a test binary whose TimescaleDB container met a reaper that was shutting down (Docker Desktop: `Reaper handshake failed`, the package then runs unreaped) still has that container removed once the binary ends. Only that binary's container is removed, never another.

**Architecture:**
- `internal/db/testdb/reaper.go` (new): `start` labels its container with a random per-binary id (`dev.noix.pulsix.testdb=<id>`). Once the container is up, `keepReaped` registers the ryuk filter `label=dev.noix.pulsix.testdb=<id>` with the session's reaper itself, synchronously: dial, write the filter, read `ACK`. On a failed handshake it asks testcontainers for the session's reaper again (the deprecated but kept `testcontainers.NewReaper`, which replaces a reaper that is no longer running) and retries every 500 ms for at most 30 s. The acknowledged connection is kept in a package variable and never closed: the process exit closes it, which is what makes the reaper remove the container ten seconds later.
- `start` (`testdb.go`) calls it after the port wait. When no reaper acknowledges within the wait, `start` terminates the container and fails, so nothing is left running.
- Skipped when the reaper is disabled (`TESTCONTAINERS_RYUK_DISABLED`): no reaping is then the user's choice.

**Spec:** `docs/BACKLOG.md` row 3.170.

## Global Constraints
- Untouched: the 4-connection pool cap of `Open`/`OpenTraced`, `QueryFailer.Sweep`'s wait, the 3.169 port wait and the 3.73 start retry (`retry.go`).
- No `TestMain` in any package, no finalizer, no `init()`.
- The filter matches the one container this binary started (its own random label), never the session or any other container.

## Rulings
- **R1 The end-of-binary hook is the reaper, verified by our own handshake** — Go has no at-exit hook: the only in-process end of a test binary is `TestMain`, which every package would need (rejected by the dispatch), and finalizers do not run at exit. Whatever removes the container after the binary ended has to live outside the process and notice it is gone; that is exactly ryuk (a dropped TCP connection). The bug is not ryuk but that testcontainers' handshake result is only logged from a goroutine; doing a handshake of our own makes the result visible and synchronous — cost if wrong: a reaper that acknowledges and then dies leaks as before (not observed: a shutting-down ryuk closes the connection without `ACK`).
- **R2 Always register, do not detect** — `start` does not try to find out whether testcontainers' own handshake failed (that needs a hook on its process-wide logger and races its goroutine). It always registers its own filter; with a healthy reaper that is one more connection, closed at exit like the others — cost if wrong: a few milliseconds per test binary.
- **R3 The filter is a per-binary random label, not the session labels** — the reaper prunes containers, networks, volumes and images by the filter; a label only this binary's container carries can match nothing else. testcontainers' own session filter is unchanged — cost if wrong: none; the session filter still covers the container too.
- **R4 A new reaper comes from `testcontainers.NewReaper`** (deprecated, kept for the compose module) — it reuses the session's reaper while running and creates the next one once the old is gone (name, socket mount, port and wait strategy are testcontainers' own), and returns its endpoint. Re-implementing that lookup would copy internals. Used with a `//nolint:staticcheck` naming this row — cost if wrong: a testcontainers upgrade that removes it breaks the build loudly, not the cleanup silently.
- **R5 No acknowledgement within 30 s terminates the container and fails `start`** — a silent leak is what this row removes; a package that cannot get a reaper fails with a message saying so. 30 s covers the old reaper's prune and exit (about 1.5 s in the 3.170 sweep) plus testcontainers' own 20 s reaper backoff — cost if wrong: a package fails where it would have passed and leaked.
- **R6 The provider handed to `NewReaper` is never closed** — testcontainers keeps the reaper it creates (and that reaper's provider) for later containers of the binary; closing it would break their reaper lookups — cost if wrong: one idle Docker client per test binary.
- **R7 A disabled reaper skips the guard** — with ryuk disabled testcontainers removes nothing, by the user's choice, and `NewReaper` refuses — cost if wrong: none.
- **R8 No `docs/upgrades.md` change** — test harness only.

## Review Focus
- The handshake writes exactly the filter line and accepts only `ACK\n`; EOF, a reset or another reply is a failure (`TestHandshakeRegistersTheFilter`, `TestHandshakeFailsWithoutAck`).
- A failed handshake (the shutting-down reaper) is retried against a fresh endpoint until one acknowledges, with a log line per miss (`TestKeepReapedRetriesUntilAReaperAcknowledges`).
- No acknowledgement within the wait returns an error naming the wait and the last failure (`TestKeepReapedGivesUpAfterTheWait`); an endpoint lookup that fails is retried the same way (`TestKeepReapedRetriesAFailedLookup`).
- The acknowledged connection stays open (`TestHandshakeRegistersTheFilter` checks the fake reaper sees no close).
- The leak itself: the 3.170 sweep (two packages of one session, the second started 9.6 to 11 s after the first exited) leaks before the fix and leaves nothing after it (report, not a unit test: it needs Docker Desktop's port forwarder).

## Tasks
1. This plan. Commit `docs: plan for backlog 3.170`.
2. Tests first: `internal/db/testdb/reaper_test.go` (fake reaper on a loopback listener; `keepReaped` with fakes). Then `internal/db/testdb/reaper.go` and the call in `testdb.go` `start`. Reproduction sweep before and after. Commit `fix(testdb): keep the test database reaped when the session's reaper shuts down`.
3. Backlog 3.170 done. Commit `docs: backlog 3.170 done`.
