# Probe rounds under delivery debt (backlog 3.138) — implementation plan

**Goal:** close backlog row 3.138 (`grep -nE "^\| 3\.138 " docs/BACKLOG.md`): while a round's results wait for delivery — on the probe route's lock during a reconnect's replay, or in the ack window under steady probe debt — the probe runner must stop starting rounds, so its goroutines and the results they hold stay bounded; the probe interval becomes a ceiling and the throttle is logged.

**Architecture:** agent only, inside `internal/agent/probes.Runner`. A round keeps its slot (`running`) and a runner place from dispatch until the sink returns. Two counts: `probing` (rounds whose probe runs, at most `MaxConcurrent` = 4, the load on targets as before) and `inFlight` (rounds from dispatch until the sink returned, at most `MaxRounds` = 8). A slot whose last round still waits is not started again; when it frees, the existing catch-up rule runs it once and skips what it missed. A rate-limited warning reports the skipped rounds and the longest delivery wait. No protocol, migration, API or stored-data change.

**Spec:** the backlog row. Context: 3.136 plan (`2026-11-27-agent-stream-head-of-line-3.136.md`, R7, R8, R11 and its corrected cost), 3.78 (probe ring cap), 3.80 (route invariant).

## Global Constraints
- Layers per `CLAUDE.md`. Tests: `go test -race -timeout 900s ./internal/agent/...`; never `go test ./...`, `make test` or `internal/e2e`. `golangci-lint run` and `gofmt -s -l` clean on touched packages.
- TDD; the runner's tests drive time with its fake clock and call `dispatch` directly; the agent tests drive the probe ticker and clock by hand and hold acknowledgements with the fake stream. No wall-clock sleeps beyond bounded hang guards.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 Hold the round's place across the sink (the row's first option); no ring path for live rounds.** — Why: it bounds both conditions with one rule in one place, the runner, and needs nothing from the session's routing. Under steady debt it drops work by not probing: the results that do go out are fresh, and a round's results wait at most behind seven others. The ring option drops work by evicting results already measured: under steady debt the ring would sit at its 4 MiB cap, about 30 000 results, so a live result would reach the manager about 73 s late (30 000 at 409.6 a second) while the agent keeps probing for results it then throws away; and putting live rounds into the ring during the replay means reworking the 3.80 drain-and-install invariant (drain until empty, install atomically) on a path two reviews just settled, and under debt that replay never ends. — Cost if wrong: during a reconnect replay beyond the manager's burst the agent stops probing once eight rounds wait, so the vantage's history has a gap as long as the rest of the replay (up to about 53 s at the ring cap). The current reading is not affected: live rounds go out only after the replay in either design.
- **R2 Two counts: at most 4 probing, at most 8 held.** `dispatch` starts `min(MaxConcurrent − probing, MaxRounds − inFlight)`. — Why: with the row's plain "four places across the sink", a sink that is merely slow (one ack round trip while the window is full) is added to every round's place time and cuts probe throughput where nothing is in debt; four more places let probing overlap a short delivery wait, as before this change. Eight is still a small fixed bound: eight goroutines and eight rounds' results (at most 8 × the observations of one round). — Cost if wrong: four more held rounds than the row's option.
- **R3 A slot is `running` until its sink returns,** so a slot never has two rounds held at once and its rounds reach the sink in order. — Why: the window's FIFO grant (3.136 review I1) exists because several rounds of one slot could wait at once; now they cannot. Its next round is skipped, not queued: the existing catch-up rule (`next = due + interval`, or one interval from now when further behind) runs it once when it frees. — Cost if wrong: none known; the manager's newest-reading guard (3.136 fix round 1) stays as the other side's protection.
- **R4 The throttle is logged by the runner, at most once a minute** (`throttleLogEvery`, on the runner's injected clock; the first at once, like the probe ring's eviction warning): skipped rounds (a dispatched slot more than one interval behind its due time adds `⌊behind / interval⌋`), the slots they belong to, and the longest time a round's results waited in the sink since the last line, so an operator can tell delivery debt from slow probes. A dispatch that skips nothing logs nothing. — Why: the runner is where rounds are skipped, whatever made them wait; per round would flood the journal at 20 rounds a second. — Cost if wrong: a skip after a laptop suspend is logged too (truthfully).
- **R5 Check results unaffected.** They have their own scheduler, route and sink; the ack window never holds them (3.136 R7). The agent steady-debt test sends a check result while eight probe rounds wait and expects it on the stream at once.
- **R6 Skew: unaffected.** Agent-internal scheduling; the messages, their order per slot and the ack window are as before, so any manager version sees the same stream, only fewer probe batches under debt. No `docs/upgrades.md` entry.
- **R7 The ack window's message rate is left alone** (follow-up row 3.139): a ProbeResults message per round, two per acknowledgement round trip, caps delivery by message count, not observation count; with many small rounds and a long round trip that is below the manager's budget, and now shows as skipped rounds in R4's line instead of growing memory. Coalescing rounds into fuller messages is a separate change (row 3.139).

## Review Focus
- Steady debt, runner: a sink that never returns holds at most `MaxRounds` rounds and the probe registry is called exactly that often, however many intervals pass; `MaxConcurrent` still bounds probes at once (`TestAWaitingSinkBoundsTheRoundsInFlight`).
- A slot whose results wait runs once when they are delivered, not once per missed interval, and keeps the catch-up rule (`TestASlotWhoseResultsWaitSkipsTheRoundsItMissed`).
- The throttle line: once, with skipped rounds, slots and the longest wait, then at most once a minute, summing what it covers (`TestSkippedRoundsAreLoggedAtMostOncePerPeriod`).
- Steady debt, agent: with the window shut, ten intervals of 20 slots start eight rounds, a check result still goes out at once, and acknowledgements let the held rounds out (`TestProbeRoundsStayBoundedUnderSteadyDebt`).
- Replay, agent: while the replay waits on the window, live rounds stop at eight and go out after the replayed messages (`TestProbeRoundsStayBoundedDuringAReplay`).
- Existing: `TestAtMostFourProbesInFlight`, removed/replaced/disabled slots discard their round, `TestRunTicksOnlyWhileSlotsAreAssignedAndStopsCleanly` (shutdown waits for held rounds), `TestReplacingConfigsLeaksNoGoroutines`.

## Task 1: Runner holds a round's place until its results are delivered
**Files:** `internal/agent/probes/runner.go`, `internal/agent/probes/runner_rounds_test.go` (new).
- [x] Failing tests (bound, skip, log), watched failing on the old runner; `MaxRounds`, `probing`, `running`/`inFlight` released after the sink, throttle accounting and log. Commit `fix(probes): hold a probe round's place until its results are delivered`.

## Task 2: Agent tests for both conditions
**Files:** `internal/agent/probe_debt_test.go` (new), comments in `probes_wiring.go`, `ack_window.go`.
- [x] Steady-debt and replay tests (watched failing with Task 1's runner change reverted). Commit `test(agent): probe rounds stay bounded under debt and during a replay`.

## Task 3: Docs
- [x] Backlog 3.138 → done; follow-up row for R7. Commit `docs: backlog 3.138 done`.
