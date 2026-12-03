# Go coverage catch-up, batch 1 (backlog 7.127) — implementation plan

**Goal:** shrink `scripts/coverage/go-legacy.tsv` and raise the Go global value with real behaviour tests, starting with the platform-neutral files that have the most uncovered statements. Stop at about 25–35 files or roughly 1 000 newly covered statements.

**Architecture:** test-only. Store files get integration tests through `internal/db/testdb`; services and loops get unit tests with the package's existing fakes; handlers go through `internal/api/apitest`. No production code changes.

**Spec:** `docs/BACKLOG.md` row 7.127; the list and gate rules are in the 7.126 plan (`2026-12-02-coverage-ratchet-7.126.md`).

## Global Constraints
- No production code changes. A real bug found on the way gets a `t.Skip("bug: …")` test and a line in the report.
- Tests never dial default URLs or real services; no exact Go-vs-Postgres timestamp compares.
- `go-baseline.txt` is not touched; the baseline is raised after CI's whole-module run.
- The legacy list only shrinks: a file at 80 % or more leaves it, a file that improved but stays under may have its entry raised, nothing is lowered or added.
- `*_linux.go`, `*_darwin.go`, `*_windows.go` and `*_other.go` files are left for a later batch: they measure differently on macOS and in Linux CI.

## Rulings
- R1 Database-failure branches are covered with a context that has already ended, one table-driven test per store asserting `errors.Is(err, context.Canceled)` — the branches exist to hand a failure back instead of an empty success, and that is what the test asserts — cost if wrong: none; a store that swallowed the error would fail the test.
- R2 A file leaves the list only when the package run on macOS measures it at 82 % or more, or at 80 % or more where every newly covered branch is deterministic (no timing, no platform) — entries were seeded from the lower of Linux and macOS, so a file right at 80 % on macOS could still fail CI's "remove it" check the other way round, or fall back under 80 % on Linux — cost if wrong: one list edit after CI.
- R3 Measurement is per package (`go test -race -coverprofile`), not whole-module; a file whose statements are also exercised from other packages' tests can only measure higher in CI, never lower — cost if wrong: none for removals.
- R4 Branches only reachable through a race between two transactions (`collisionFromRace`, a projection vanishing mid-propagation) stay uncovered in this batch — forcing them needs a second connection held at a precise point and would be timing-dependent — cost if wrong: those files stay a few points lower.

## Review Focus
- A store's not-found and name-taken answers that the API maps to 404 and 409: the `…AreNotFound` / `…IsNameTaken` tests per store.
- A database failure turned into an empty success: the `…SurfacesDatabaseFailures` tests.

## Tasks
1. Plan. Commit `docs: plan for backlog 7.127 Go batch 1`.
2. Per package, highest uncovered statement count first: tests, list edit, lint, `gofmt -s`. Commit `test(<pkg>): …`.
3. Backlog row 7.127: dated note with the files removed and the remaining list size; the row stays `planned`. Commit `docs: 7.127 Go batch 1 note`.
