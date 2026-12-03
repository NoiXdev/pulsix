# Go coverage catch-up, batch 3 (backlog 7.127) — implementation plan

**Goal:** empty the platform-neutral part of `scripts/coverage/go-legacy.tsv`, remove the Linux-built platform files that reach 82 % in a Linux container, and, with time left, cover the 80–90 % files with the most uncovered statements. Aim: about 1 000 newly covered statements.

**Architecture:** test-only. Stores get integration tests through `internal/db/testdb`; services and loops get unit tests with the package's existing fakes; handlers go through `internal/api/apitest`.

**Spec:** `docs/BACKLOG.md` row 7.127; the batch 1 and 2 plans (`2026-12-03-coverage-go-batch-{1,2}-7.127.md`) and the 7.126 plan for the list rules.

## Global Constraints
- No production change. A real bug found on the way gets a `t.Skip("bug: …")` test and a line in the report.
- Tests never dial default URLs or real services; no exact Go-vs-Postgres timestamp compares.
- `go-baseline.txt` is not touched. The legacy list only shrinks: no entry added, none lowered.
- Failure-path tables assert the wrap context (a `wantMsg` prefix), not only `errors.Is`; a store method that returns the driver's error unwrapped keeps an empty prefix with a comment pointing at backlog 7.128.
- Loops are driven by injected clocks or an already-ended context, not by waiting on real tickers.

## Rulings
- R1 A platform-neutral file leaves the list only at 82 % or more in its package run on macOS — the margin covers the macOS/Linux gap — cost if wrong: one list edit after CI.
- R2 A `*_linux.go` (or `!windows`) file leaves the list only at 82 % or more in a `golang:1.27.4` container run of its package; a package whose tests need Docker or a database inside the container is skipped and named in the report — CI measures on Linux, a Mac cannot build those files — cost if wrong: one list edit after CI.
- R3 Measurement is per package (`go test -race -coverprofile`), as CI's profiles are — cost if wrong: none for removals.
- R4 A database-failure branch inside one transaction is reached with a context the test ends from inside the transaction (a callback the store calls), or with a transaction already aborted; branches reachable only through a concurrent writer at a precise moment stay uncovered — cost if wrong: those files stay a few points lower.
- R5 A loop without a clock seam (`requestnotify.Run`) is driven with an already-ended context: one scan, then return; the ticker is never waited on — cost if wrong: none; the loop's select is what is pinned.

## Review Focus
- A pairing hand-off answered with garbage, an empty answer or a refusal: `TestRequestPageReadsTheAnswer` (agent/pairing).
- An adoption whose serial another organization already holds is refused as unknown and changes nothing: `TestAdoptCertificateStoreFailures` (agents).
- Local checks stored in shapes the agent never sends read back as a known report or name the host: `TestLocalChecksReadBackTheStoredShapes` (agents).
- The per-package failure tables: each asserts the step's wrap text.

## Tasks
1. Plan. Commit `docs: plan for backlog 7.127 Go batch 3`.
2. Per package, platform-neutral entries first: tests, list edit, `golangci-lint`, `gofmt -s`. Commit `test(<pkg>): …`.
3. Linux files in a `golang:1.27.4` container (R2); list edit with the package's commit.
4. With time left: the 80–90 % files with the most uncovered statements.
5. Backlog row 7.127: dated batch-3 note; the row stays `planned`. Commit `docs: 7.127 Go batch 3 note`.
