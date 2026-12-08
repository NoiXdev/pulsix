# The SMTP settings page shows a stored password that does not open (backlog 2.161) — implementation plan

**Goal:** after a restore under a different master key, `GET /api/v1/admin/settings/smtp` answers 200 with the host, port, user name, sender and STARTTLS, plus `password_does_not_open: true`; the Outgoing mail page shows that as a hint asking the admin to enter the password again. `PUT` without a password answers the SMTP test's 422 ("open the stored SMTP password: it does not open with this master key"); `PUT` with a password (or an empty one, which clears it) saves and fixes it. A database failure stays the generic 500.

**Architecture:**
- `internal/setup`: new `Service.StoredSMTP(ctx) (StoredSMTP, error)`, the settings page's read. It loads the blob like `LoadSMTP` (shared `loadSMTPBlob`), tries to open the password and reports a failure as `StoredSMTP.PasswordDoesNotOpen` instead of an error; the password itself is never returned. Not configured stays `ErrNotFound`/`mail.ErrNotConfigured`, a store or unmarshal failure stays an error.
- `internal/api`: `GET` uses `StoredSMTP` and adds `password_does_not_open` (omitted when false) to the body. `keepStoredPassword` maps `mail.ErrPasswordDoesNotOpen` to the same 422 as the test (one shared message constant).
- SPA: regenerated `schema.d.ts`; `SmtpSettingsPage` shows a `role="alert"` notice when the flag is set (same look as the backup page's storage error), i18n en + de.

**Spec:** `docs/BACKLOG.md` row 2.161 (context: row 2.159, `mail.ErrPasswordDoesNotOpen`).

## Global Constraints
- No migration, no protocol change; the stored blob is unchanged.
- The password never leaves the manager, opened or not.

## Rulings
- **R1 A flag in the GET body, not an error status** — the admin needs the non-secret fields to fix the settings, and the read never needs the password — cost if wrong: one optional field in the API.
- **R2 The service decides (`StoredSMTP`), the handler only copies** — CLAUDE.md layering; `LoadSMTP` keeps its error contract for the mailer — cost if wrong: two small methods sharing `loadSMTPBlob`.
- **R3 `password_does_not_open` is omitted when false** (`omitempty`, like the other optional fields) — existing clients and mocks stay valid — cost if wrong: a client must read a missing field as false.
- **R4 `PUT` without a password answers 422 instead of saving the unopenable blob again** (dispatch) — saving silently would keep a broken mailer while the page says "saved" — cost if wrong: an admin who only wants to change the host must also enter the password, which the hint asks for anyway. The "remove the stored password" switch (sends `""`) also saves.
- **R5 Backup settings have no such gap** — `backup.Service.Settings` (GET) and `SaveSettings` without a secret (PUT) never open the S3 secret, so both work after a restore under another key; the list's `storage_error` and the destination test already name a secret that does not open. No change. A related, larger gap found while checking (a stale S3 secret also fails a folder destination) goes to a new idea row (2.162) — cost if wrong: none for this item.
- **R6 No `docs/upgrades.md` change** — one optional response field, no stored-data change.

## Review Focus
- A password that does not open: GET 200 with the fields and the flag, no password, no cipher text (`TestSMTPSettingsShowAPasswordThatDoesNotOpen`); PUT without a password 422 with the test's text, PUT with one 204 and the flag gone (same test).
- A database failure on GET and PUT stays the generic 500 (the route walks in `db_failure_routes_test.go`, unchanged).
- Service: `TestStoredSMTP` (not configured, opens, does not open, store failure, damaged blob).
- SPA: the notice shows only with the flag (`SmtpSettingsPage.test.tsx`).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.161`.
2. Go, tests first: `internal/setup/service_failures_test.go` (`TestStoredSMTP`), `internal/api/setup_handlers_test.go` (`TestSMTPSettingsShowAPasswordThatDoesNotOpen`). Then `internal/setup/service.go`, `internal/api/setup_handlers.go`. Commit `fix(api): the SMTP settings read a password that does not open`.
3. SPA, test first: `web/src/features/instance/SmtpSettingsPage.test.tsx`; then `api-gen.sh`, `SmtpSettingsPage.tsx`, `web/src/i18n/{en,de}/instance.ts`. Commit `feat(web): the mail page asks for the password again when it does not open`.
4. Backlog 2.161 done, 2.162 idea; user docs in the docs clone. Commit `docs: backlog 2.161 done; 2.162`.
