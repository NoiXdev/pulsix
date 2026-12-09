# The rest of the store errors get context (backlog 7.129) — implementation plan

**Goal:** every store method that returns the database driver's error unwrapped names what it did (`fmt.Errorf("list members: %w", err)`), in the packages 7.128 did not touch; plus the items 7.128 left open (bare `tx.Commit` results, the TOTP store's `begin: %w`, the stale "prefix may be empty" comment). No behaviour change.

**Architecture:** production change in the SQL stores only; the failure tables pin each new prefix. Errors are wrapped with `%w`, so `errors.Is`/`errors.As` (`pgx.ErrNoRows`, `db.IsUniqueViolation`, `context.Canceled`) see through them. Same conventions as `2026-12-07-wrap-store-errors-7.128.md`.

**Spec:** `docs/BACKLOG.md` row 7.129; CLAUDE.md "Errors: wrap with context".

## Global Constraints
- Sentinels a store maps (`ErrNotFound`, `ErrSlugTaken`, …) are returned exactly as before; only the driver-error branch gains context. `mapErr`-style helpers take the statement's name (7.128 R1).
- Each new prefix is asserted by a failure table row (`errors.Is(err, context.Canceled)` plus `strings.HasPrefix`); tables that cannot fail a statement with a dead context use `testdb.QueryFailer.Fail(query, 1)`.
- Every changed file keeps at least 80 % statement coverage; golangci-lint and `gofmt -s` clean.

## Rulings
- R1 The scan is an AST pass over `internal/**` (non-test, non-generated, no agent code) that lists `if err != nil { return …, err }` after a direct database call, and returns whose last value is a direct database call. Each hit is classified by hand: true case (the store returns the driver's error), or false positive (the error already carries context, comes from a callee that wraps, is a transaction callback's result that the callee's own steps wrapped, or is not a database error). The list is in the report — cost if wrong: a missed method, found by the next scan.
- R2 Wording follows 7.128: a short verb and object (`list members`, `revoke invite`); a mapping helper takes the op and wraps its default branch only — cost if wrong: a reworded log line.
- R3 Commit failures: `QueryFailer.FailAny(n)` counts every statement the query tracer sees, and pgx runs `tx.Commit` as an `Exec("commit")`, so `Sweep` fails the commit as its last step; the bare `tx.Commit` results are wrapped (`commit …: %w`) and pinned by a sweep or by `FailAny` armed on the commit's step — cost if wrong: an unpinned wrap.
- R3a A sweep reaches a COMMIT only when the operation ran a statement of its own in that transaction (an empty transaction's commit is not counted), so the commit tests run one statement inside it; the last failed step is asserted, or any step where the commit is not last (a savepoint release, chain's log-only sweep).
- R4 The nine stale "a prefix may be empty" comments say what the table asserts now (the prefix is always set); a row that still has `""` is filled in the same change — cost if wrong: none.
- R5 Helpers whose callers all wrap stay bare (7.128 R7); a transaction callback's final `return err` stays when each step inside it wrapped — cost if wrong: none.
- R6 One commit per package or small group, `fix(<pkg>): wrap the store's driver errors`.

## Review Focus
- A missing row stays a 404: the sentinel branches are untouched; pinned by the existing not-found tests of each store and `internal/api` runs with `-run` where handlers match on errors.
- A text the API or a test matches on: wrapped errors only gain a prefix; `strings.Contains`/`HasPrefix` matches on the driver's text are checked per package.

## Tasks
1. Plan. Commit `docs: plan for backlog 7.129`.
2. Per package: failure rows first, then wrap; `go test -race`, `golangci-lint`, `gofmt -s`; commit.
3. 7.128's leftovers: browserpush and auth TOTP commits and `begin TOTP transaction`; the nine comments.
4. Backlog row 7.129 done.
