# Window functions in per-vantage rules (backlog 3.140) — implementation plan

> **For agentic workers:** steps use checkbox (`- [ ]`) syntax.

**Goal:** backlog 3.140: a per-vantage rule may use the window functions a combined rule can (`avg`/`min`/`max`/`rate` over a time window), evaluated over that vantage point's own series in `probe_samples`; the refusal in `internal/rules/vantage.go` (3.77 R3) is lifted.

**Architecture:** `WindowRequest` gains `Vantage` (`""` = the combined series). `WindowRequests` stops skipping vantage tuples and stamps each request with its tuple's vantage; `buildInputs` hands a vantage's windows to that vantage's input only. The host's one window statement (`window_sql.go`) gets a second branch: a request with a vantage aggregates `probe_samples` for (org, host, check, vantage, item, metric) through `probe_samples_lookup_idx`, one without one aggregates `check_samples` exactly as before. The SPA's rule dialog stops saying windows are unavailable per probing point.

**Spec:** the backlog row; 3.77's plan (`2026-11-28-rules-per-vantage-3.77.md`, R3, R6) and 3.32's (`2026-11-28-evaluation-per-org-3.32.md`, R5); the window semantics of `window_sql.go`.

## Global Constraints
- Layers per `CLAUDE.md`; package tests only (`go test -race -timeout 900s ./internal/rules/...`); never `go test ./...`, `make test` or `internal/e2e`.
- `golangci-lint run` and `gofmt -s -l` clean on touched packages before each commit; SPA `npx vitest run <files>`, `npm run lint`, `npx tsc -b`.
- No migration, no generated code, no API or agent protocol change. Go ns vs Postgres µs: no exact time compares in tests.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 A vantage's window reads that vantage's series only.** A per-vantage rule's `avg(http.response_ms, 5m)` on the manager's tuple aggregates the manager's `probe_samples` of that (host, check, item, metric); never the combined series and never another vantage's. — The point of judging a vantage is its own history; the combined series is the representative's, which switches between vantages. — Cost if wrong: none known.
- **R2 One window statement per evaluated host, per-vantage requests riding in it** (not a per-organization read). The statement unnests the requests once and runs two lateral branches, `check_samples` for requests without a vantage and `probe_samples` for those with one; a host whose rules ask for no window still issues none. — 3.32 R5 kept windows per host on purpose: the requests come out of each host's `Load` inside its own claim transaction and every window is measured back from that host's evaluation `now`; one read per organization would need every host of the batch loaded before any is evaluated, i.e. restructuring `ProcessDue`'s one-transaction-per-host design. Riding in the existing statement means a host with combined windows pays nothing more, a host with only per-vantage windows pays the one statement a combined window would, and an organization without windowed per-vantage rules pays nothing at all (pinned). Bounded per host by `MaxWindowsPerRule` per rule and `MaxWindow` (24 h), as before. — Cost if wrong: one statement per evaluated host that has a windowed per-vantage rule, the same price combined windows already pay.
- **R3 Which metrics: all numeric ones of a vantage-capable plugin; no extra refusal.** `probe_samples` stores every non-error reading of every metric a vantage reports (`probes.SQLStore.RecordVantage`), and the combined result of a synthetic check is a re-stamped copy of one vantage's round (`probes.combineVantages`), so the vantage series carries every metric the combined series does. The checks that already apply (numeric metric, the rule's own check, a vantage-capable plugin) confine a window to those metrics, so a further refusal could never fire and is not added. Pinned by `TestPerVantageWindowOnEveryVantageMetric` (every numeric catalogue metric of every vantage-capable plugin validates per vantage). A metric an older agent does not send has no samples for that vantage: R4 applies. — Cost if wrong: a future combined-only metric would never match per vantage; it would have to add a refusal in `validateVantage`.
- **R4 Missing data: the combined evaluator's semantics, unchanged.** A window aggregates the numeric samples at or after `now − length` within ±`WindowValueBound`; a gap only thins it; a window with no sample is absent, so the rule does not match (never zero, never unknown); `rate` over one sample is 0. An erroring round writes no sample (like `check_samples`), so a vantage that errors has a gap. — Same answer for the same question on both series. — Cost if wrong: none beyond the combined rules' own.
- **R5 Index: none needed, no migration.** `probe_samples_lookup_idx (org_id, host_id, check_key, vantage, item, metric, at DESC)` (00098) is exactly the lookup's equality prefix plus its range column. 00150 is not taken. Pinned by `TestVantageWindowUsesTheLookupIndex` (EXPLAIN). — Cost if wrong: a later migration adds one.
- **R6 Version skew.** No schema change, so a 3.77 manager may run beside this one or after a rollback: it loads a windowed per-vantage rule, its `WindowRequests` skips vantage tuples, the windows are absent and the rule never matches for a vantage (state ok); nothing fails. Saving such a rule through a 3.77 manager is refused (422). Noted in `docs/upgrades.md`. — Cost if wrong: text only.
- **R7 SPA:** the dialog has no window controls of its own (windows are written in expression mode and validated by the server); only the per-vantage hint says windows are unavailable. It now says time windows read that probing point's own history. EN and DE.

## Review Focus
- Each vantage's windows from its own series, a gap thinning one, an empty one absent, the combined untouched: `TestWindowsReadEachVantagesOwnSeries` (SQL).
- Requests carry the vantage and each input sees its own: `TestWindowRequestsCarryTheVantage`, `TestEvaluateJudgesEachVantageOnItsOwnWindow` (pure).
- End to end through the ticker, a gap vantage included: `TestPerVantageWindowRuleJudgesEachVantage` (SQL).
- No extra statement for organizations without windowed per-vantage rules; one per host otherwise, shared with combined windows: `TestWindowStatementsOnlyForWindowedRules`.
- Validation lifted: `TestBuildRulePerVantage` (window case accepted), `TestPerVantageWindowOnEveryVantageMetric`.
- Index: `TestVantageWindowUsesTheLookupIndex`.

## Task 1: Rules engine and the window statement (`internal/rules`)
**Files:** `vantage.go` (lift), `evaluate.go` (`WindowRequest.Vantage`, `WindowRequests`, `buildInputs`), `window_sql.go` (vantage array, `probe_samples` branch), tests in `evaluate_vantage_test.go`, `service_vantage_test.go`, `window_vantage_sql_test.go`; `export_test.go` exports the statement for EXPLAIN.
- [x] Failing tests; implementation. Commit `feat(rules): window functions over a vantage point's own series`.

## Task 2: SPA (`web/src`)
**Files:** `i18n/en/checks.ts`, `i18n/de/checks.ts` (`perVantageHint`), `features/checks/RuleDialog.vantage.test.tsx` (the hint no longer refuses windows).
- [x] Commit `feat(web): time windows on a single probing point`.

## Task 3: Docs
- [x] `docs/BACKLOG.md` 3.140 done (and 3.77's "left out" note), `docs/upgrades.md` (R6). Commit `docs: backlog 3.140 done`.
