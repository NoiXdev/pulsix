# Go coverage catch-up, batch 4 (backlog 7.127) — implementation plan

**Goal:** about 1 000 newly covered statements towards the 95 % global target, in the files with the most uncovered statements, now all at 80 % or more. `internal/jobs` and `internal/runrequests` are out of scope (another item works there).

**Architecture:** test-only. Services get unit tests with scripted fakes declared in the test files; handlers go through `internal/api/apitest`; stores through `internal/db/testdb`; loops through injected clocks or an already-ended context.

**Spec:** `docs/BACKLOG.md` row 7.127; the batch 1–3 plans (`2026-12-03-coverage-go-batch-{1,2,3}-7.127.md`).

## Global Constraints
- No production change. A bug found on the way gets a `t.Skip("bug: …")` test and a backlog row.
- Tests never dial default URLs or real services; no exact Go-vs-Postgres timestamp compares.
- No process-wide state (rlimits, signals, environment, default logger) is changed without restoring it; where that is not possible, a re-executed helper subprocess.
- `go-baseline.txt` is not touched; the legacy list gets no entry and no lowered value.
- Failure tables assert the wrap prefix; an empty prefix carries a comment naming backlog 7.128. A service that hands its store's error back unchanged is asserted with `errors.Is` on the injected error, the comment saying so.
- A test that pins unintended behaviour says so in its name and comment and gets a backlog row.

## Rulings
- R1 Targets are ranked by uncovered statements per file from a merged profile of the `rest` group plus `internal/api`, measured on main's code (a `git archive` of 1102dfe8) — the profile CI's gate reads, without `internal/e2e` — cost if wrong: a less productive order, nothing more.
- R2 Behaviour paths first (refusals, edge branches, service rules, loops), store-failure rows only where one table reaches many statements at once — the dispatch's preference — cost if wrong: fewer statements per hour.
- R3 Service-level failure tables use an in-memory scripted store that fails the n-th call of a named method, so each step of a multi-step operation is reached without a database — cost if wrong: none; the store's own wrapping is pinned by its integration tests.
- R4 The global number "after" is measured the same way as "before" (R1) on the branch; the gate's own number also includes `internal/e2e`, so the two differ slightly — cost if wrong: the reported delta is off by the e2e share, which this batch does not change.
- R5 A failure in the middle of a transaction is reached with `testdb.QueryFailer`, a `pgx.QueryTracer` and `pgx.BatchTracer` for `testdb.OpenTraced` that starts the nth run of one named sqlc query with an ended context; it lives in the test harness (`internal/db/testdb`, excluded from the gate, no non-test importer) instead of one wrapper per store — cost if wrong: one small harness file to move.
- R6 API refusal paths are reached by walking the OpenAPI document with the existing schema sampler (`walkOperations`): every organization route with an id, as owner with unknown and malformed ids, as an outsider and as a viewer; the instance routes likewise. The walks pin the statuses the product returns (owner: 400, 404 or 422 for an unknown id; outsider: 403; viewer write: 403; allow-listed routes their own status, each with its reason) and compare row counts of every table with an org_id (every public table for the instance walk), discovered from the catalog, before and after; audit_events, sessions and webauthn_ceremonies are left out with their reasons (review fix round 1) — cost if wrong: a new route with another answer needs an allow-list entry, and the failure says where.

## Review Focus
- Incident writes refuse invalid input before any store call: `TestServiceRefusesInvalidInputBeforeTheStore` (incidents).
- An update posted under a lagging clock never precedes the newest one: `TestPostUpdateNeverPrecedesTheNewest` (incidents).
- Unknown and malformed ids on every organization and instance route never 5xx and create nothing: `TestIDRouteWalk`, `TestInstanceRouteIDWalk` (api).
- A viewer's write to any organization route is 403, an outsider's request 404 or 403: `TestOutsiderAndViewerOrgRouteWalk` (api).
- Each statement of a multi-step write fails named and rolls back: the `*NamesEveryFailingStatement`/`*Steps*` tests per package (shared, agents, alertroutes, virt, oncall, workers, chain, incidents, probes, rules, personalnotify).

## Tasks
1. Plan. Commit `docs: plan for backlog 7.127 Go batch 4`.
2. Per package, in ranking order: tests, `golangci-lint`, `gofmt -s`. Commit `test(<pkg>): …`.
3. Re-measure (R4); backlog row 7.127 gets a dated batch-4 note with the global number before and after; the row stays `planned`. Commit `docs: 7.127 Go batch 4 note`.
