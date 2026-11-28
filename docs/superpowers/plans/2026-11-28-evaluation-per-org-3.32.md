# Evaluation inputs per organization (backlog 3.32) — implementation plan

**Goal:** close backlog row 3.32 (`grep -nE "^\| 3\.32 " docs/BACKLOG.md`): one evaluation tick must stop reading an organization's monitored-host list, resolve bundle, group bundle and rule list once per host.

**Architecture:** two changes, both invisible to the pure evaluator. (1) The check context a host's `Load` asks for (`rules.HostChecks.ContextForHost`, adapted in `internal/app`) comes from one new `checks.Service.ResolveForEvaluation`, which resolves the host (with its local checks) and its monitoring groups from the **same** organization inputs, and takes those inputs from 3.19's generation-keyed cache when the service has one. (2) `EvalSQLStore.ProcessDue` binds a per-batch memo into the context it hands each host; `Load` reads an organization's rules (`ListRules` + decode) once per batch through it. Claim, lock order and the one transaction per host are untouched.

**Spec:** the backlog row. Context: `internal/rules/{ticker,due_sql,load_sql}.go`, `internal/app/rules_ports.go`, `internal/checks/{resolver,resolve_cache,groups}.go`, 3.19's plan (`2026-11-27-heartbeat-resolve-cache-3.19.md`), 3.133a's cluster pass (`internal/alerts/service_cluster.go`).

## Measurement (before)
`TestEvaluationTickReadsOrganizationInputsOnce` (`internal/app`): one organization, 200 monitored hosts (197 ordinary + a 3-node Proxmox cluster), 5 monitoring groups each binding a disk check and a group rule, seeded checks and rules, one tick of the default batch. **19 026 statements in as many round trips, 95.1 per host, 4.9–7.5 s per tick** (no `-race`). Of each host's 95, 72 are its resolve inputs: `ListAllHosts` 1, `ListCheckDefinitions` 2, `ListMonitoringGroups` 2, selector expansions (`QueryHosts`) 12, `ListAgentLocalChecks` 1 — every one wrapped by the org scope in begin / `set_config` / commit — and `ListAllHosts` plus each expansion return rows for the whole organization, so the tick reads O(hosts²) rows. `ListRules` runs 200 times. A second tick with nothing written costs the same.

## Measurement (after)
Cold tick 6 063 statements in 5 463 round trips (30.3 / 27.3 per host, 1.2–1.4 s); warm tick 5 616 in 5 016 (28.1 / 25.1 per host). The organization's inputs load once (cold) or not at all (warm); `ListRules` once. The tracer counts batched statements too (the org scope sends begin, `set_config`, a single-row statement and commit as one batch), which the first "before" run missed; re-measured with it, the before figure is unchanged (the resolve reads were all multi-row).

## Global Constraints
- Layers per `CLAUDE.md`. Tests: `go test -race -timeout 900s ./internal/rules/... ./internal/checks/... ./internal/db/...`, `./internal/app/...` and `./internal/alerts/...` likewise; never `go test ./...`, `make test`, `internal/e2e`.
- No migration, no generated code, no agent or API change. `golangci-lint run`, `gofmt -s -l` clean.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 Build it.** — Why: three quarters of a tick's statements are per-organization reads repeated per host, quadratic in rows; the measurement leaves no doubt. — Cost if wrong: none beyond the code.
- **R2 Resolve inputs from 3.19's cache, not from a per-tick memo.** `checks.Service.ResolveForEvaluation(ctx, org, host) (ResolvedSet, []Group, error)` reads the organization's generation (one primary-key read per host) and resolves from the cached inputs while the token is unchanged and they are younger than 60 s; without `WithResolveCache` it loads them once (today: twice). This overrides 3.19's R5 ("the rule evaluation stays uncached") for the evaluation. — Why: the generation is exact (a write moves it in its own transaction), so a host is judged against what an uncached resolve would read at that instant, and the inputs survive across ticks: a converged fleet's tick loads them not at all. A per-tick memo would be stale for up to a batch and reload every tick. — Cost if wrong: a write path the triggers miss judges hosts against a resolve up to 60 s old (3.19's R4 net), the same exposure heartbeats already accept.
- **R3 Rules once per organization per batch.** `ProcessDue` binds a memo (organization → decoded rules) into each host's context; `Load` fills it on an organization's first host, on that host's claim transaction as today, and reuses it for the batch's later hosts of that organization. A failed read is not memoised. Without the memo (a direct `Load`) it reads as before. — Why: rules have no generation, and a rule write marks no host dirty, so a rule edit already reaches each host only at its next evaluation (within its 15 s heartbeat); the memo adds at most one batch (bounded by the batch deadline, 60 s, typically well under a second) to that. — Cost if wrong: a rule edit committed mid-tick reaches the rest of that tick's hosts of its organization one tick later.
- **R4 Claim order, locks, transactions untouched.** Hosts are not regrouped by organization: the claim's `next_due_at` order, one transaction per host, `LockOneEvalCursor` first, the cluster pass's advisory lock inside the node's transaction — all as before. Hosts of different organizations share one batch; the memo and the cache are keyed by the organization of each host's own cursor row, and the resolve runs under that organization's scope (RLS) as before.
- **R5 Per-host reads stay per host:** current values, states, flapping counts, facts, presence, decisions (organization and host in one query), local checks, windows, the generation read; the client absent days read (clients with an agent only) is left per host.
- **R6 Equivalence through the production wiring.** The old shape is an uncached checks service with a batch of one (each batch one host, so each memo holds one host's read); the new one is the cached service with the default batch, with a second organization whose rules differ evaluated in the same tick. Two rounds (open, then change and close) compare check states, state changes, roll-ups, next due times and alerts — host alerts and the cluster pass's merged alerts — by host and cluster name.
- **R8 3.19's R5 is overridden, and its records say so** (fix round 1, review M1): the 3.19 backlog row, 3.19's plan R5 and `ResolveHostWithLocal`'s doc comment no longer name the rule evaluation as an uncached caller. — Why: whoever reasons about how stale an evaluation can be reads those first. — Cost if wrong: none.
- **R7 A test-only tracer constructor** `db.OpenAsRoleWithTracer` / `testdb.OpenTraced` to count statements. Production never passes a tracer.

## Review Focus
- Results identical to the per-host path, cluster alerts included: `TestBatchedEvaluationMatchesPerHostEvaluation` (`internal/app`).
- Organization inputs read once per tick, resolve inputs not at all on a warm tick: `TestEvaluationTickReadsOrganizationInputsOnce`.
- No organization's rules reach another's hosts in a shared batch: `TestBatchReadsEachOrganizationsRulesOnce` (`internal/rules`, two organizations interleaved).
- A write between hosts reaches the next host's resolve (generation): `TestResolveForEvaluationSeesAWriteAtOnce` (`internal/checks`); cached and uncached agree for every host: `TestResolveForEvaluationAgreesWithTheUncachedResolve`.

## Task 1: `checks.Service.ResolveForEvaluation`
**Files:** `internal/checks/resolve_cache.go` (method), `internal/checks/resolve_cache_test.go`.
- [x] Failing tests; method. Commit `perf(checks): resolve a host and its groups for evaluation from one cached input set`.

## Task 2: Wire it and memoise rules per batch
**Files:** `internal/app/rules_ports.go` (+ test fake), `internal/rules/due_sql.go`, `internal/rules/load_sql.go`, `internal/rules/batch_memo.go` (+ test), `internal/db/db.go`, `internal/db/testdb/testdb.go`, `internal/app/rules_eval_fleet_test.go`.
- [x] Failing measurement and equivalence tests; wiring; memo. Commit `perf(rules): read an organization's evaluation inputs once per tick`.

## Task 3: Docs
- [x] Backlog 3.32 → done with the numbers; 3.38's note. Commit `docs: backlog 3.32 done`.
