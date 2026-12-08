# Go coverage catch-up, batch 6 (backlog 7.127) — implementation plan

**Goal:** raise Go statement coverage from 94.64 % (69 482 of 73 416, macOS, main 20679ad9) to 95 %, with margin for Linux: at least 95.2 % on macOS, about 410 newly covered statements. Then `go-baseline.txt` reads 95 and 7.127 is done.

**Architecture:** test-only. The legacy list is already empty; what is left is about 3 900 uncovered statements spread over some 1 100 files, mostly one error branch each. Batch 6 takes the largest clusters that a behaviour test reaches without a new harness: the parsers' malformed inputs (agentdist `machosig`, `pkgcheck`), the claim and source failures of `internal/jobs`, the service fakes of `internal/runrequests`, the worker and its runner, then store and service sweeps (`testdb.QueryFailer`) where a flow has none yet.

**Spec:** `docs/BACKLOG.md` row 7.127; the batch 1–5 plans (`2026-12-0{3,7}-coverage-go-batch-*-7.127.md`).

## Global Constraints
- No production change. A bug found on the way gets a `t.Skip("bug: …")` test and a backlog row, unless the fix is small and clearly a bug.
- Every test asserts behaviour: the refusal's sentinel and its text, the state a failure leaves, or the value returned. No test only runs code.
- Tests never dial default URLs or real services; no exact Go-vs-Postgres timestamp compares; no unrestored process-wide state.
- Sweeps keep to the testdb limits: at most a few connections held at once, a transaction per subtest cleaned up by that subtest's own `t`.
- Packages run alone with `-timeout` (900 s, `internal/api` 1800 s) and under `-race` for every touched package; no whole-module `go test ./...`; `golangci-lint` and `gofmt -s` clean.

## Rulings
- R1 Targets are ranked from batch 5's merged profile (the `rest` group plus `internal/api` on macOS, gate exclusions applied) and checked per package with `-coverprofile` while working; no whole-module measurement runs until the end, because the full suite runs alongside — cost if wrong: a less productive order, and the running count is off by the files changed since batch 5 (the end measurement decides).
- R2 The global number is measured once at the end the way batches 4 and 5 did (the `rest` group plus `internal/api`, no `internal/e2e`, exclusions applied, macOS, no `-race`) — cost if wrong: the Linux number differs by the e2e share and the platform files; the 0.2-point margin is for that.
- R3 Parser tests break real fixtures one field at a time (the Mach-O fixtures, a xar written by the test) and pin both the sentinel and the message, so each case proves it reached the check it names — cost if wrong: none.
- R4 Unreachable statements are left uncovered rather than reached through test-only seams (pkgcheck's panic on a bundled certificate, its `stored` error inside `file`, which `checkAllFiles` already ran) — cost if wrong: a few statements.
- R5 `go-baseline.txt` goes to 95 only if the end measurement is at least 95.1 % on macOS; otherwise to the measured value minus 0.1, and 7.127 stays `planned` — cost if wrong: CI fails on Linux and the baseline is lowered by hand.
- R6 Measured result (R2 method, branch HEAD 4005ce0e): 95.20 % (69 869 of 73 393), against 94.64 % (69 482 of 73 416) on main 20679ad9: about 390 newly covered statements (the totals differ slightly between the two runs' builds). `cmd/covgate` over the same profiles with the new baseline passes the global rule (95.19 % against 95.0) and fails only the macOS-only files batch 5 already listed (`service/darwin.go`, `pairing/peer_darwin.go`, `supervisor/system_other.go`, `supervisor/run.go` without its Linux half), which Linux CI does not measure that way — cost if wrong: Linux lands below 95.0 by more than the tolerance and the baseline is lowered by hand.

## Review Focus
- A malformed Mach-O header, load command, signature index or code directory is refused with the sentinel and message of its own check, and a SHA-1 code directory is checked page by page: `TestVerifyRefusesMalformedLoadCommands`, `TestVerifyRefusesAMalformedSignatureBlob`, `TestVerifyAcceptsASHA1CodeDirectory` (machosig).
- A malformed xar, table of contents, Scripts entry or cpio is refused, never read past: `TestVerifyRefusesMalformedArchives`, `TestVerifyRefusesAMalformedSignatureEntry` (pkgcheck).
- Per later task: each failing source or store step reaches the caller with its cause, or leaves its work for the next tick.

## Tasks
1. Plan. Commit `docs: plan for backlog 7.127 Go batch 6`.
2. agentdist parsers (R3, R4). Commit `test(agentdist): …`.
3. In ranking order (R1), per package: tests, `golangci-lint`, `gofmt -s`, the package under `-race`. Commit `test(<pkg>): …` per package.
4. Measure (R2); `go-baseline.txt` (R5); backlog row 7.127 with a dated batch-6 note. Commit `docs: 7.127 Go batch 6 note`.
