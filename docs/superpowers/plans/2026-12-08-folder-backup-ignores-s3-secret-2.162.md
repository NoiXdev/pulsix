# The folder destination never opens the stored S3 secret (backlog 2.162) — implementation plan

**Goal:** an instance that once used S3, and whose master key has changed since, backs up to its folder: the list, download, delete, `Status`, manual and scheduled backups and the destination test of folder settings never open, need or fail on the stored S3 secret. The S3 destination keeps today's behaviour, including the 422 / `storage_error` "open the stored backup storage secret: it does not open with this master key".

**Architecture:** `internal/backup` only. One helper, `Service.secretFor(destination, blob)`, opens the sealed secret only when `destination` is S3 and returns "" otherwise. `current` (behind `Destination`, `StartManual`, `List`, `Open`, `Delete`, `Status`) and the scheduled run (`runSlot`) pass the stored destination; `Test` passes the tested one. The handlers are unchanged: they already map what the service returns.

**Spec:** `docs/BACKLOG.md` row 2.162 (context: rows 2.159 and 2.161, `ErrStorageUnavailable` and the secret's wording).

## Global Constraints
- No migration, no API or SPA change; the stored blob keeps its shape.
- The secret never leaves the manager, opened or not.

## Rulings
- **R1 Saving as folder keeps the sealed secret, unopened** — the SPA sends the S3 fields (endpoint, bucket, prefix, access key, path style) with every save, folder included, and the service stores them, so switching back to S3 shows them again with "a secret key is stored". Dropping the secret alone would leave a half S3 configuration that fails validation on the way back and forces the admin to find the secret again although nothing about it changed. A stale secret is harmless now: nothing opens it while the folder is the destination, and once the admin switches back to S3 the list and the destination test name it ("it does not open with this master key"), and the existing "remove the stored secret" switch or a new secret fixes it — cost if wrong: a sealed secret under an old key stays in the settings row until the admin replaces it; it is undecryptable without that key.
- **R2 The destination being used decides, not the stored one** — `Test` tests the drafted settings, so a folder draft never opens the secret even when the stored destination is S3, and an S3 draft without a new secret opens the stored one (today's behaviour) even when the stored destination is folder — cost if wrong: none beyond R1.
- **R3 The service decides, the handlers stay as they are** — CLAUDE.md layering; the API's error mapping (2.159) already covers both outcomes — cost if wrong: none.
- **R4 No API-level test** — no handler changes; the service tests cover every path that reached `openSecret`, and the API's existing route tests pin the mapping — cost if wrong: a handler that opens the secret on its own would slip through, but none does (`grep openSecret`).
- **R5 No `docs/upgrades.md` change** — no stored-data or protocol change.

## Review Focus
- Folder settings with a secret that does not open: `Destination`, `List`, `Open`, `Delete`, `Status`, `StartManual`, `Test` (folder draft) and `RunDue` all work, and the folder storage is built with an empty secret (`TestFolderDestinationNeverOpensTheS3Secret`).
- S3 settings with that secret: every one of those paths still fails with the secret's text, the scheduled run records it and mails the admins (`TestS3DestinationStillNeedsTheS3Secret`; `Test` and `Destination` also in `TestOnlyDestinationFailuresAreStorageUnavailable`).
- Saving as folder without a secret keeps it, and switching back to S3 without one keeps and uses it (`TestSavingAsFolderKeepsTheS3Secret`).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.162`.
2. Tests first in `internal/backup/secret_destination_test.go`, then `secretFor` in `internal/backup/settings.go`, used by `current`, `Test` and `runSlot` (`internal/backup/ticker.go`). Commit `fix(backup): the folder destination never opens the S3 secret`.
3. Backlog 2.162 done. Commit `docs: backlog 2.162 done`.
