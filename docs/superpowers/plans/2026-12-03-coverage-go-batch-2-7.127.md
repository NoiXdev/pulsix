# Go coverage catch-up, batch 2 (backlog 7.127) — implementation plan

**Goal:** shrink `scripts/coverage/go-legacy.tsv` further with real behaviour tests, starting with the largest platform-neutral files batch 1 left (`internal/app/app.go`, `internal/backup/restore.go`, `internal/api/job_sse.go`, `internal/grpcsrv/testfakes.go`), then the other platform-neutral entries by uncovered statement count. Stop at about 30 files or roughly 1 000 newly covered statements.

**Architecture:** test-only, plus one pure file move (R1). Stores and wiring get integration tests through `internal/db/testdb`; services and adapters get unit tests with the package's existing fakes; handlers go through `internal/api/apitest`.

**Spec:** `docs/BACKLOG.md` row 7.127; batch 1's plan (`2026-12-03-coverage-go-batch-1-7.127.md`) and the 7.126 plan for the list rules.

## Global Constraints
- No production behaviour change. A real bug found on the way gets a `t.Skip("bug: …")` test and a line in the report.
- Tests never dial default URLs or real services; no exact Go-vs-Postgres timestamp compares.
- `go-baseline.txt` is not touched. The legacy list only shrinks: no entry added, none lowered.
- `*_linux.go`, `*_darwin.go`, `*_windows.go` and `*_other.go` stay for a later batch.
- Failure-path tables assert the wrap context (a `wantMsg` prefix or substring), not only `errors.Is` (batch-1 review).
- Loops are driven by injected clocks or sleeps, not real tickers (batch-1 review).

## Rulings
- R1 `internal/grpcsrv/testfakes.go` becomes `testfakes_test.go` by a pure `git mv`, and its legacy entry goes — every identifier in it is unexported and only `_test.go` files of the same package use it, yet as a non-test file it compiled the `testing` and `bufconn` packages into the manager binary and counted 277 test-harness statements as production code — cost if wrong: none at run time (no non-test file references it, the build proves that); a future non-test user would fail to compile and would have to move a helper back.
- R2 A file leaves the list only at 82 % or more in its package run on macOS — the margin covers the macOS/Linux gap; nothing measured here is platform-specific — cost if wrong: one list edit after CI.
- R3 Measurement is per package (`go test -race -coverprofile`); CI runs the same per-package profiles (no `-coverpkg`), so the numbers carry over — cost if wrong: none for removals.
- R4 A database-failure branch inside one transaction is reached with a transaction already aborted by a failed statement, or a context already ended; the test asserts the branch's wrap text — cost if wrong: none; a swallowed error fails the test.
- R5 Branches reachable only through a concurrent writer at a precise moment (another manager migrating during a restore) stay uncovered — forcing them is timing-dependent — cost if wrong: those files stay a few points lower.

## Review Focus
- The pure move of R1: `git show --stat` shows a rename at 100 % similarity.
- A restore that loads a backup whose tables, columns or row counts do not match: `TestCopyTablesRefuses…` in `internal/backup`.
- A job event stream whose access ends mid-stream: the `job_sse` tests in `internal/api`.
- Build's failure paths close what they opened and name the cause: `TestBuild…` in `internal/app`.

## Tasks
1. Plan. Commit `docs: plan for backlog 7.127 Go batch 2`.
2. grpcsrv: the move (R1), then `server.go`. Commit `test(grpcsrv): …`.
3. Per package, highest uncovered count first (app, backup, api, then the smaller ones): tests, list edit, `golangci-lint`, `gofmt -s`. Commit `test(<pkg>): …`.
4. Backlog row 7.127: dated batch-2 note; the row stays `planned`. Commit `docs: 7.127 Go batch 2 note`.
