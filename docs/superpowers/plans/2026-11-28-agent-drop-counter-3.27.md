# Agent drop counter on the heartbeat (backlog 3.27, the cheap half) — implementation plan

**Goal:** the check and probe results the agent drops from its disconnect buffers (the ring overflowing in `handleResults` / `bufferProbeResults`, the put-back after a failed reconnect replay in `activateChecks` / `replayProbeResults`) are counted, carried on the heartbeat, stored by the manager and shown on the host page — the counts on the agent card, the latest loss of check results (how many, and the span of their own timestamps) on the Checks tab beside the graphs it left a gap in.

**Architecture:** `checks.Ring.Put` also reports the oldest and newest timestamp of what it evicted. The agent's `dropCounter` (`internal/agent/drops.go`) sums check and probe drops since the process started and keeps the latest check loss; a successful check replay closes the loss. Every heartbeat carries `Heartbeat.result_drops = 10` (`ResultDrops {since, check_results, probe_results, last_check_loss {count, oldest, newest}}`). The manager validates it (`agents.ResultDrops`) and writes it with the heartbeat's own statement into six nullable `host_agents` columns (migration 00144). The agent DTO gains `result_drops` and `last_check_loss`; `HostAgentCard` shows the counts, `HostChecksCard` the latest loss.

**Spec:** backlog row 3.27 (only its "cheap half"); dispatch scope: `/metrics` is out (v0.6).

## Global Constraints
- Layers per `CLAUDE.md`; package tests only (`go test -race -timeout 900s ./internal/<pkg>/...`, `internal/api` with `-timeout 1800s -run …`); never `go test ./...`, `make test` or `internal/e2e`. `internal/backup` and `internal/db` suites run for the migration.
- `golangci-lint run` on touched packages, `gofmt -s -l` clean; SPA `npx vitest run <files>`, `npm run lint`, `npx tsc -b`.
- Generated code only through `make buf-generate`, `make sqlc`, `npm run api:gen`.
- Proto additive; migration additive (00144); timestamps truncated to microseconds before they are stored or compared.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 Cumulative since the agent process started, not per interval.** The heartbeat carries running totals and the start time; the manager replaces, never adds. — Why: a heartbeat the manager fails to store loses nothing (the next one carries the same total), and replacing is idempotent across manager replicas. — Cost if wrong: a per-interval history (a graph of drops) needs a table later; the totals stay a correct input to it.
- **R2 The agent keeps the counter in memory only.** — Why: what it counts is the in-memory ring; a restart loses the ring itself, so a persisted counter would count only half of the restart's loss. Results still in the ring when the agent stops are lost uncounted (left out, logged nowhere new). — Cost if wrong: a file in the data directory, later.
- **R3 The manager persists the latest report in `host_agents` (migration 00144), no new table.** Six nullable columns: `result_drops_since`, `dropped_check_results`, `dropped_probe_results` (the totals, replaced on every heartbeat; NULL when the heartbeat carries no report) and `check_loss_count`, `check_loss_oldest`, `check_loss_newest` (the latest loss, replaced only by a heartbeat that carries one). A renewal keeps all six, a re-enrollment resets them (like the other reports). — Why: one row per agent, written by the statement that already runs every 30 s; no retention job, no backup fixture beyond the existing row. — Cost if wrong: earlier losses than the latest are not kept.
- **R4 Restarts are shown, not hidden.** The card reads "since the agent started at <time>": a restart is visible as a later start and totals that began again. The latest loss outlives a restart (R3), so the explanation of an older gap does not vanish with an upgrade. — Cost if wrong: an operator adds up totals across restarts by hand.
- **R5 A loss is one outage.** Drops between two successful check replays form one loss: its count and the oldest and newest of the dropped samples' own timestamps (the agent's clock — the same clock the graph's samples carry, so the span matches the gap exactly). — Cost if wrong: two outages without a successful reconnect in between read as one span.
- **R6 What counts:** ring evictions only (age and, for probes, the size cap), on both paths. Not counted: results dropped as unencodable (`unsentAfter`'s encode failure), as invalid UTF-8 or over-long after redaction — a broken result, not a lost sample of a working check, and already logged. Probe results count apart (their samples belong to other hosts' synthetic checks) and have no span.
- **R7 Not reported is not zero.** No `result_drops` on the heartbeat (an agent older than 3.27) stores NULL totals and the GUI reads "Not reported"; an agent that dropped nothing reports 0. An invalid `since` is treated as not reported; a loss with count 0, invalid timestamps or oldest after newest is ignored; totals above `math.MaxInt64` are clamped. Timestamps are truncated to microseconds.
- **R8 Where it shows.** Agent card (Connection tab): "Dropped results" — "Not reported", "None since <start>", or "<n> check results, <m> probe results since <start>" (warning colour when not zero). Checks tab, inside the checks card beside the readings and graphs: the latest loss while its newest sample is under 30 days old ("The agent dropped <n> check results it could not deliver: samples from <oldest> to <newest>; the graphs have a gap there."). — Cost if wrong: copy and a threshold.
- **R9 Manager-side counts left out.** Ingest rejections (`recordCheckResults`) and pacing (`ingest_budget.go`) are counted per manager process and per stream, not per agent run; storing them per host means a write on the ingest path and a lifetime of their own. They stay log lines for v0.6's metrics endpoint.
- **R7a (during Task 4) The API omits unknown reports instead of sending null.** huma cannot mark an object field nullable, so `result_drops` and `last_check_loss` are `omitempty`: absent is "not reported". — Cost if wrong: none for the SPA (it tests presence); an API client must not read absence as zero, which the field docs say.
- **R10 Version skew.** Older agent → newer manager: totals NULL ("Not reported"). Newer agent → older manager: field 10 is an unknown field and ignored. Older manager reading the new columns: they are nullable and unread. No `agent.yaml` change.

## Review Focus
- A counter never reads zero for an agent that does not report: `TestHeartbeatStoresResultDrops` (nil report → NULL), `TestDropsInputOf` (agentapi, absent message → nil), SPA "not reported".
- Each drop path counts exactly what was evicted: `TestRingPutReportsEvictedSpan`, `TestBufferOverflowIsCounted`, `TestFailedReplayPutBackIsCounted`, `TestProbeDropsAreCounted`.
- Losses: a reconnect closes a loss, the next outage starts a new one: `TestDropCounterLossEndsOnReconnect`.
- The latest loss survives a heartbeat without one and a renewal, not a re-enrollment; µs truncation: `TestHeartbeatStoresResultDrops`.
- Heartbeat carries the report from the first heartbeat on: `TestHeartbeatCarriesResultDrops`.

## Task 1: Protocol
- `Heartbeat.result_drops = 10`, `ResultDrops`, `ResultLoss` in `proto/pulsix/agent/v1/agent.proto`; `make buf-generate`.
- Test: `TestResultDropsFieldNumbers` (`internal/pb`): an older encoding without field 10 decodes to nil; a new one round-trips.
- [x] Commit `feat(proto): heartbeat carries the agent's result drops`.

## Task 2: Agent counter
- `checks.Evicted` gains `Oldest`, `Newest`; `drops.go`: `dropCounter{noteChecks(Evicted), noteProbes(Evicted), reconnected(), report() *agentpb.ResultDrops}`; wiring in `handleResults`, `activateChecks`, `bufferProbeResults`, `replayProbeResults`, `sendHeartbeat`.
- Tests: `TestRingPutReportsEvictedSpan`, `TestDropCounterLossEndsOnReconnect`, `TestBufferOverflowIsCounted`, `TestFailedReplayPutBackIsCounted`, `TestProbeDropsAreCounted`, `TestHeartbeatCarriesResultDrops`.
- [x] Commit `feat(agent): count dropped results and report them on the heartbeat`.

## Task 3: Manager store
- Migration `00144_host_agents_result_drops.sql`; `RecordAgentHeartbeat`, `UpsertHostAgent` (reset); `agents.ResultDrops`, `CheckLoss`, `HeartbeatReport.Drops`, `Agent.Drops`, `Agent.LastCheckLoss`; `Store.Heartbeat` takes the drops; `agentapi.heartbeatReportOf` maps them.
- Tests: `TestHeartbeatStoresResultDrops` (agents, testdb), `TestHeartbeatBoundsResultDrops` (agents, testdb), `TestDropsInputOf` and `TestHeartbeatStoresResultDrops` (agentapi); backup and db suites.
- [x] Commit `feat(agents): store the agent's result drops from the heartbeat`.

## Task 4: API and SPA
- `agentDTO.result_drops` (nullable `{since, check_results, probe_results}`), `agentDTO.last_check_loss` (nullable `{count, oldest, newest}`); `npm run api:gen`; `HostAgentCard` row, `HostChecksCard` notice; i18n en/de.
- Tests: `TestAgentDTOReportsResultDrops` (api), `HostAgentCard.test.tsx` ("dropped results"), `HostChecksCard.test.tsx` ("the agent's latest loss"), `agentDrops.test.ts`.
- [x] Commit `feat(web): show the agent's dropped results beside the host's checks`.

## Task 5: Docs
- Backlog 3.27 → done (cheap half; what was left out); `docs/upgrades.md` (00144, field 10, skew).
- [x] Commit `docs: backlog 3.27 done`.

## Fix round 1 (review `3.27-review.md`, 2026-11-28)
- **R11 `since` is the clock now minus the process's monotonic uptime, taken at each report, on the agent (finding 1).** The proto carries only `since`, so the manager cannot tell "started days ago" from "started before the clock was set"; deriving it on the agent needs no protocol change and corrects itself once the host's clock is set. `since` may now move by seconds as the clock is adjusted (NTP slew; a suspended host's monotonic clock pauses), so "a markedly later since" means a restart (API doc). — Cost if wrong: a protocol field for the uptime later. Test: `TestDropCounterSinceFollowsTheCorrectedClock`.
- **R12 The manager holds the agent's times to the samples' rule (finding 2):** a `since` or a loss's `newest` more than `checks.MaxFuture` (2 min, now exported from `internal/checks`) ahead of the manager's clock is refused — no totals, or no loss (the stored one is kept); `maxPast` is not applied (a start or a loss may be old). The SPA also stops naming a stored loss dated more than an hour ahead of the browser. Tests: `TestHeartbeatBoundsResultDrops` (since/loss in the future, a loss 1 min ahead kept), `agentDrops.test.ts`. The drop tests now use times relative to the clock.
- **Finding 3:** `TestDropCounterIsSafeAcrossGoroutines` (checked to fail under `-race` with the probe path's lock removed).
- Finding 4 (user docs) is the controller's.
