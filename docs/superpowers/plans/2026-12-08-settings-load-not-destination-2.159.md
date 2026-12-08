# A database failure loading the SMTP or backup settings is no longer shown as the destination's error (backlog 2.159) — implementation plan

**Goal:** on `POST /api/v1/admin/settings/smtp/test`, `POST /api/v1/admin/backups/settings/test` and `GET /api/v1/admin/backups`, a failure to load the stored settings answers with the API's generic 500 (logged, no internal text). The destination's own failures keep today's answers and texts: 502 for the SMTP server, 422 for the backup storage, `storage_error` on the list.

**Architecture:** the services mark the destination's failures, the handlers map only the marked ones to the destination's answer and send everything else to the existing 500 path (`mapSetupErr`, `mapBackupErr`).
- `internal/mail`: new sentinel `ErrDelivery`. `SMTP.Test` wraps what `deliver` returns in an unexported `deliveryError` whose `Error()` is the inner text and whose `Unwrap() []error` yields `ErrDelivery` and the cause. A settings-load error stays unmarked.
- `internal/backup`: the existing `ErrStorageUnavailable` becomes the mark of every destination failure. An unexported `unavailableError` (same shape as above) marks, without changing the text, what `Destination` and `Test` get from the stored secret, `storageFor` and `Probe`. `loadBlob` errors stay unmarked. `List` and `Status` wrap a `Destination` error as `ErrStorageUnavailable` only when it is marked; a settings-load failure is returned as is.
- `internal/api`: the SMTP test maps `ErrNotConfigured` to 409, `ErrDelivery` to 502 with the text, the rest through `mapSetupErr`. The backup test maps `ErrInvalid` through `mapBackupErr`, `ErrStorageUnavailable` to 422 with the text, the rest through `mapBackupErr`. The list shows `storage_error` only for `ErrStorageUnavailable`; a `Status` failure is only logged when it is `ErrStorageUnavailable` after a failed list.

**Spec:** `docs/BACKLOG.md` row 2.159, pinned by the skipped `TestSettingsTestsHideADatabaseFailurePinsABug` (`internal/api/db_failure_routes_test.go`).

## Global Constraints
- No migration, no protocol change, no SPA change; the texts of the real destination errors are unchanged.
- The route walks in `db_failure_routes_test.go` check the three routes fully (the `mislabelled` excuses go).

## Rulings
- **R1 Mark the destination's failures, not the settings-load failures** — the handler then defaults to 500 for anything new a future change adds before the dial or the probe — cost if wrong: a new destination failure that is not marked shows as 500 instead of its text; the service tests pin the marks.
- **R2 Text-preserving marker types instead of `fmt.Errorf("%w: %w", sentinel, err)`** — the 502 and 422 details stay byte-for-byte what they are today, without stripping prefixes in the handler — cost if wrong: two tiny types.
- **R3 Reuse `backup.ErrStorageUnavailable` as the destination mark** (doc comment widened) rather than a second sentinel — List already uses it for exactly this meaning — cost if wrong: `find` (Delete, Open, download) now carries the mark too; `mapBackupErr` has no case for it, so those routes still answer 500.
- **R4 A stored S3 secret that does not open with the master key stays a destination failure (422, `storage_error`)** — today's explicit, admin-actionable text ("it does not open with this master key"), and `TestUnreadableStoredSettings` pins it; it is not a database failure — cost if wrong: none for 2.159.
- **R5 An SMTP settings-load failure answers 500, except a stored password that does not open with the master key** — `setup.LoadSMTP` wraps that one in the new `mail.ErrPasswordDoesNotOpen` (reported through the loader like `ErrNotConfigured`), and the SMTP test answers it as the backup test answers its own secret that does not open: 422 "open the stored SMTP password: it does not open with this master key", without the cipher's detail (review minor 1, fix round 1). A database failure or a damaged blob stays the generic 500; "not configured" stays 409 — cost if wrong: none beyond the wording.
- **R6 No `docs/upgrades.md` change, user docs none** — only an error's status and text change.

## Review Focus
- A database failure on each of the three routes: generic 500, no driver text (`TestSettingsTestsHideADatabaseFailure`, the route walks without excuses).
- Real destination failures keep their answers: broken folder → 422 naming the folder (`TestBackupSettingsTest`), unlistable folder and unbuildable S3 → `storage_error` (`backup_lifecycle_test.go`), SMTP refusal → 502 with the server's text (`TestSMTPSettingsTestShowsTheServersRefusal`), not configured → 409, a password that does not open → 422 naming it (`TestSMTPSettingsTestNamesAPasswordThatDoesNotOpen`).
- Service marks: `TestTestMarksOnlyTheConversationsFailures` (mail), `TestOnlyDestinationFailuresAreStorageUnavailable` (backup).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.159`.
2. Tests first: unskip and rename the pinning test, drop `mislabelled`, add the API test for the SMTP refusal and the service tests; watch them fail. Then the marks in `internal/mail/smtp.go`, `internal/backup/settings.go`, `internal/backup/listing.go`, and the mapping in `internal/api/setup_handlers.go`, `internal/api/backup_handlers.go`. Commit `fix(api): a database failure loading the SMTP or backup settings answers 500`.
3. Backlog row 2.159 to done, new idea row 2.160. Commit `docs: backlog 2.159 done; 2.160`.
