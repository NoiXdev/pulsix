# Per-file coverage floor and global coverage ratchet (backlog 7.126) — implementation plan

**Goal:** owner decision 2026-12-02, "test min pro Datei ist 80 % und globale Test-Coverage ist 95 %", for Go and the SPA. Every file must reach 80 % statement coverage, except today's offenders on a checked-in legacy list that can only shrink; the global statement coverage may not fall below a checked-in baseline that ratchets toward 95 %.

**Architecture:** one evaluator, `internal/covgate` (stdlib only) behind a thin `cmd/covgate`, reads measured per-file statement counts (a merged Go `-coverprofile`, or vitest's `json-summary`), the side's legacy list and baseline from `scripts/coverage/`, and fails or advises. `scripts/coverage-gate.sh` keeps its per-package table and adds `-coverprofile` to the same group runs, computes the exclusions once and hands them to covgate. The web job adds the `json-summary` reporter and runs `scripts/coverage-spa.sh`.

**Spec:** `docs/BACKLOG.md` rows 7.126 (this gate) and 7.127 (catching up to the targets).

## Global Constraints
- The existing per-package floors (80 %, 90 % for the listed packages) and vitest's 70 % thresholds stay; the new checks are additional.
- One coverage run per side: no second `go test` or vitest pass.
- Same exclusions as the per-package gate; the generated-header test, the harness list and the `cmd/...` rule are not repeated in covgate.
- Linux CI decides: seeds come from a Linux run, and CI publishes the raw measurements so the seeds can be regenerated from CI itself.
- CI never rewrites the list or the baseline.

## Rulings
- R1 One Go evaluator for both sides (`internal/covgate`, `cmd/covgate`) instead of awk for Go plus a node script for the SPA — one implementation of the list and baseline rules, table-driven tests, and the web job already sets up Go — cost if wrong: the web job compiles a small stdlib-only program (seconds).
- R2 Go per-file counts come from `-coverprofile` added to the gate's existing group invocations, one profile per group, merged by block; a block in several profiles is covered when any profile covers it — no extra run — cost if wrong: none; `-cover` already instruments.
- R3 Exclusions are computed once in `coverage-gate.sh` and written to `exclusions.txt` (`pkg <import path>` for `cmd/...`, the harness packages and the wholly generated packages; `file <import path>` for every file with a "Code generated … DO NOT EDIT." header before its package clause). The harness list moves from the awk condition into a bash array that both the table and the file use — cost if wrong: none; one list, two readers.
- R4 Statements, not lines, for both sides and both rules — matches the per-package gate and vitest's statement summary — cost if wrong: a file can pass on statements and look lower on lines in the HTML report.
- R5 All comparisons use integer arithmetic on counts (hundredths of a point for recorded values); a legacy entry records the measured value truncated to 0.1 — no float edge cases; truncation never records more than was measured — cost if wrong: a file may lose under 0.1 points unnoticed.
- R6 Global tolerance 0.1 points below the baseline (owner), also at 95 % — measurement noise (timing-dependent branches under `-race`) — cost if wrong: a real 0.1-point loss passes once.
- R7 Raise hint at baseline + 0.5 or more, or at 95 when that is closer (review M1); the hint is the measured value truncated to 0.1, capped at 95; a baseline above 95 is an input error — the ratchet stops at the target — cost if wrong: none.
- R8 A listed file that is not measured (deleted, renamed, now excluded, or not built on Linux) fails with "remove it" — the list must stay true — cost if wrong: a rename needs a list edit in the same change.
- R9 A listed file that rose but stays under 80 % prints a notice with its new value; only reaching 80 % fails — the owner's rule is shrink-only, not tighten-each-entry — cost if wrong: an entry may sit below the file's real value until someone raises it.
- R10 The grow warning compares the list with `origin/main`'s copy when that ref resolves; CI fetches `main` at depth 1 first, and a failed fetch drops the warning with a note, never the gate — cost if wrong: a list addition passes without the warning in that run; review still sees the diff.
- R11 The Go ratchet runs only when every `go test` invocation passed — failing tests lower the numbers and would bury the real failure under coverage noise — cost if wrong: a run with a failing test shows no per-file result.
- R12 Files live in `scripts/coverage/`: `go-legacy.tsv`, `go-baseline.txt`, `spa-legacy.tsv`, `spa-baseline.txt`, each with a comment header saying how to regenerate it — cost if wrong: none.
- R13 Seeds: Go from a Linux run of the three groups in `golang:1.27.4` (arm64, Docker socket, ansible-core 2.21.4, unprivileged user), the SPA from the json-summary of a local run (the SPA does not differ by platform; identical to the owner's list). Each Go entry is the lower of the Linux run and the macOS run from main 413d05d0 where both measured the file, truncated to 0.1; Linux-only files take their Linux value; list membership follows Linux. Where the container itself differed from CI, the macOS value stands in: `internal/e2e/e2e.go` (no docker CLI in the container, so the ansible scenario skipped) and the mysql, postgres, redis and snmp check packages (their TLS and UDP tests failed through `host.docker.internal`). The Go baseline is 90.5, 0.1 under the corrected Linux value of 90.60 — cost if wrong: an entry or the baseline sits a few tenths below what CI measures until regenerated from CI's artifact; a file CI measures at 80 % or more while listed fails "remove it" and needs a one-line edit.
- R14 CI uploads `coverage-go` (the three profiles and `exclusions.txt`) and `coverage-spa` (`coverage-summary.json`), 14 days, on success and failure; `covgate -write-legacy … -write-baseline …` regenerates the seeds from them — cost if wrong: two small artifacts per run.
- R15 A file with zero statements is skipped by every rule (type-only TS files, Go files with only empty bodies) — cost if wrong: none.
- R16 Two files that straddled the floor by machine or by test timing get direct tests instead of a list entry: `internal/alertroutes/follow_sql.go` (75 % or 87.5 % depending on whether a tick was cancelled mid-read) and `internal/agent/pairing/console_unix.go` (45 % where there is no `/dev/console`, 82 % where there is) — a flaky file at the floor would fail CI either way — cost if wrong: none.

## Review Focus
- An unlisted file under 80 % fails: `TestEvaluate/new_file_under_floor_fails`.
- A listed file that reached 80 % fails with "remove it": `TestEvaluate/listed_file_reached_floor_fails`.
- A listed file below its recorded value fails: `TestEvaluate/listed_file_dropped_fails`.
- A listed file not measured on Linux fails with "remove it": `TestEvaluate/listed_file_not_measured_fails`.
- Global under baseline minus tolerance fails, within tolerance passes: `TestEvaluate/global_below_baseline_fails`, `/global_within_tolerance_passes`.
- Raise suggested, capped at 95: `TestEvaluate/raise_suggested`, `/raise_capped_at_target`.
- The list grew compared to main: `TestEvaluate/list_grew_warns`.
- Blocks merged across profiles, exclusions applied: `TestParseGoProfiles`.
- Absolute vitest paths made relative to the web root: `TestParseVitestSummary`.
- The bash side hands cmd, harness and generated files to covgate: `scripts/coverage-gate-test.sh`.

## Tasks
1. Plan, backlog rows 7.126 (in progress) and 7.127 (planned). Commit `docs: plan for backlog 7.126`.
2. `internal/covgate` (`percent.go`, `listfile.go`, `goprofile.go`, `vitest.go`, `evaluate.go`, `main.go`) with tests; `cmd/covgate/main.go`. Interface: `covgate.Main(args []string, stdout, stderr io.Writer, getenv func(string) string) int`. Commit `ci(coverage): add the per-file and global coverage evaluator`.
3. `coverage-gate.sh`: harness array, `exclusions.txt`, `-coverprofile`, covgate call; `scripts/coverage-gate-test.sh`; `scripts/coverage-spa.sh`; vitest `json-summary`; CI steps and artifacts. Commit `ci(coverage): gate every file at 80 % and ratchet the global value`.
4. Seeds in `scripts/coverage/`. Commit `ci(coverage): seed the legacy lists and baselines`.
5. CLAUDE.md Testing section; backlog 7.126 done. Commit `docs: coverage policy in CLAUDE.md, backlog 7.126 done`.
