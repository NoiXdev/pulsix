# Store methods wrap the driver's error (backlog 7.128) — implementation plan

**Goal:** every store method that 7.127 batches 1–4 found returning the database driver's error unwrapped names what it did (`fmt.Errorf("list zones: %w", err)`), so a log line can be attributed. No behaviour change: every sentinel and every status code stays as it is.

**Architecture:** production change in the SQL stores of inventory, hosts, workers, browserpush, rollout, sshconf, auth, preferences, playbooks, checks, agents and audit; their failure tables fill in the expected prefix. Errors are wrapped with `%w`, so `errors.Is` and `errors.As` (`db.IsUniqueViolation`, `pgconn.PgError`) see through them.

**Spec:** `docs/BACKLOG.md` row 7.128; CLAUDE.md "Errors: wrap with context".

## Global Constraints
- A sentinel the store maps (`ErrNotFound`, `ErrNameTaken`, `ErrInUse`, `ErrInvalidInput`, …) stays exactly as it was returned before; only the driver-error branch gains context.
- Each failure table that had an empty prefix (batch 1 tables, and the rows with a 7.128 comment) asserts the new prefix; the comment goes.
- Every changed file keeps at least 80 % statement coverage.

## Rulings
- R1 The packages' `mapErr`/`mapWriteErr` helpers (inventory, hosts, sshconf, playbooks, auth's account store) take an `op` and wrap only their default branch — one change covers every caller and keeps the sentinel branches untouched — cost if wrong: none for status codes; a reworded log line.
- R2 Wording follows the package's wrapped neighbours: a short verb and object (`list zones`, `get host`, `lock rollout link`); browserpush keeps its "the" style and says `read the key pair` / `insert the key pair` so it does not repeat the service's `load the push keys` — cost if wrong: a reworded message.
- R3 The sweep covers every bare driver error in the packages already touched, not only the listed methods (hosts tags, `QueryHosts`, `OrgsWithoutDefaultZone`; workers `Create`, `Touch`, `AddCertificate`; rollout `CreatePairing`, `ConsumeSlot`, `HostNamesWithPrefix`, `InsertDevice`, `IsWaiting`; sshconf's `mapErr` paths; agents `Touch`; browserpush `InsertKeys`; auth account, passkey, token and TOTP stores) — the dispatch asks for it — cost if wrong: more lines to review.
- R4 A bare `tx.Commit(ctx)` result stays unwrapped (browserpush `ReplaceKeys`, `register`, `Confirm`; auth `ConfirmEnrol`, `ReplaceRecoveryCodesWith`): `testdb.QueryFailer` matches named sqlc queries only, so the wrap would be an untested branch in each file; listed as a follow-up — cost if wrong: commit failures stay hard to attribute.
- R5 Where the service also wraps (rollout `take a device slot: consume device slot: …`), both stay: the store names the statement, the service the step — cost if wrong: a longer message.
- R6 `ForgetItem`/`ForgetMetric` wrap the transaction's whole error as `forget item: …`/`forget metric: …`, the step errors and the caller's `Within` error included; `errors.Is` still finds them — cost if wrong: a longer message.
- R7 Helpers every caller already wraps stay as they are (workers `insertCert`, the revocation feed's `Next`, wrapped by the watcher) — cost if wrong: none.
- R8 Comments in service tests that pointed at 7.128 (hosts, runrequests, incidents) say the store wraps — cost if wrong: none.

## Review Focus
- An unknown row stays a 404, never a 500: the sentinel branches are untouched (R1); pinned by the existing not-found tests (`TestSQLStoreLocksAndUnknownRows` sshconf, `TestSQLStoreUnknownRows` rollout, the hosts and inventory store tests) and by the `internal/api` handler tests of these stores, run with `-run`.
- A taken name or broken reference stays 409/422: `mapWriteErr` keeps its sentinels; the inventory and sshconf store tests pin them.
- The failure tables: each row asserts `errors.Is(err, context.Canceled)` and the store's prefix.

## Tasks
1. Plan. Commit `docs: plan for backlog 7.128`.
2. Per package (sshconf, inventory, hosts, workers, browserpush, rollout, auth, preferences, playbooks, checks, agents, audit): fill in the failure table first and watch it fail, then wrap; `go test -race`, `golangci-lint`, `gofmt -s`. Commit `fix(<pkg>): wrap the store's driver errors`.
3. `internal/api` with `-run` over the handlers of these stores.
4. Backlog row 7.128 done. Commit `docs: backlog 7.128 done`.
