# The step-up window compares the database's clock with the manager's (backlog 2.163) — implementation plan

**Goal:** every session and auth timestamp that the manager compares with its own clock is written from that clock, and every expiry the database checks against a manager-written instant is checked against the manager's time. A database host whose clock is minutes off the manager's (Docker Desktop's VM after the Mac slept, a host without NTP) no longer closes the step-up window early or stretches it, and no longer shifts session, ceremony or enrolment lifetimes.

**Architecture:**
- `internal/db/queries/auth.sql`: `CreateSession` takes `mfa_at` (set by Go when the session is created complete), `MarkSessionMFAComplete` and `RefreshPasswordProof` take `now` for `mfa_at` and their liveness check. `GetSession`, `RevokeReplacedSession`, `LockSession` and `ClaimUnlockAttempt` take `now` for `expires_at > now`. `UpsertTOTPSecret` takes `now` for `pending_created_at`.
- `passkeys.sql` `TakeCeremony`, `accounts.sql` `GetAccount` (active-session count) and `tokens.sql` `TouchAPIToken` (throttle against the written value) likewise.
- `auth.Sessions` passes `s.now()` (truncated to microseconds) everywhere; `Passkeys`/`TOTP` pass their clocks through the store interfaces (`TakeCeremony(ctx, id, now)`, `UpsertTOTPSecret(ctx, userID, sealed, now)`); `screenlock.NewSQLStore(q, now)` gets a clock; `accounts.Store.GetAccount(ctx, id, now)` gets the service's.

**Spec:** `docs/BACKLOG.md` row 2.163.

## Global Constraints
- No migration and no column default change: only query parameters change. No protocol change.
- Postgres keeps microseconds: written instants are truncated to `time.Microsecond` in Go, and tests compare stored times with a tolerance.

## Rulings
- **R1 `mfa_at` is written from `Sessions.now`** in all three writers (create complete, factor completion, password re-proof) — the step-up check (`FactorFresh`) compares it with the manager's clock, so both sides must be one clock — cost if wrong: none; the column keeps its meaning.
- **R2 Session liveness is checked against the manager's time** (`GetSession`, `MarkSessionMFAComplete`, `RefreshPasswordProof`, `RevokeReplacedSession`, `LockSession`, `ClaimUnlockAttempt`, the account page's active-session count) — `expires_at` is already written from `Sessions.now`, and API and personal tokens already check expiry with a `now` argument — cost if wrong: managers with different clocks disagree on a session's last minutes, as they already do for tokens.
- **R3 WebAuthn ceremonies, pending TOTP enrolments and the API token touch throttle follow the same rule** — the ceremony's `expires_at` (5 min TTL) is written from Go and was checked against the database's `now()`, so a skew over five minutes failed every passkey ceremony; `pending_created_at` is swept with the reaper's Go cutoff; the touch throttle compared a Go-written `last_used_at` with `now()` — cost if wrong: none, each is a parameter.
- **R4 Display-only stamps keep `now()`** (`last_sign_in_at`, `password_only_signin_at`, `revoked_at`, `locked_at`, `used_at`, `confirmed_at`, passkey `last_used_at`, `lock_pin_prompted_at`, personal token touches) — nothing compares them with Go time (they are shown or tested for NULL only), so moving them fixes nothing — cost if wrong: a shown time is off by the skew.
- **R5 The API gate keeps `time.Now()`** (`requireFreshFactor`) — production builds `Sessions` with `time.Now` (`app.go`), so it is the same clock; `api.Deps` has no general clock and adding one is beyond this bug — cost if wrong: a test cannot skew the gate's clock separately from the sessions'.
- **R6 Clock injection follows each package's shape:** `screenlock.Service` has no clock, so its SQL store gets one in its constructor; `accounts.Service` has one, so `Store.GetAccount` takes `now` (as `ClaimFactorAttempt` and the token lookups do) — cost if wrong: a constructor or method signature.
- **R7 No admin-visible change and no upgrade note** — with synced clocks every answer is the same; a rolling upgrade sees the same columns — cost if wrong: none.

## Review Focus
- A manager clock 10 min ahead of or behind the database: a session created complete, completed by a factor or re-proven by password is fresh at once and stale exactly after `StepUpWindow` on the manager's clock (`TestStepUpWindowFollowsTheManagerClock`).
- Session expiry under skew: a session the manager's clock has expired is refused by `Lookup`, `StillValid`, `LockLive` even while the database's `now()` says live, and the reverse (`TestSessionExpiryFollowsTheManagerClock`); screen lock (`TestSQLStoreFollowsTheManagerClock`), account page count (`TestGetAccountCountsSessionsByTheManagerClock`).
- A passkey ceremony under skew (`TestCeremonyExpiryFollowsTheManagerClock`); pending TOTP stamp (`TestPendingEnrolmentIsStampedByTheManagerClock`); token touch (`TestTouchLastUsedThrottlesOnTheWrittenTime`).

## Tasks
1. This plan. Commit `docs: plan for backlog 2.163`.
2. `mfa_at` from the manager's clock: test `internal/auth/step_up_clock_sql_test.go`; `auth.sql` (three writers), `make sqlc`, `session.go`, `session_password_only.go`. Commit `fix(auth): stamp the step-up proof from the manager's clock`.
3. Session liveness by the manager's clock: tests in `step_up_clock_sql_test.go`, `internal/screenlock/store_sql_test.go`, `internal/accounts/store_sql_test.go`; `auth.sql`, `accounts.sql`, `session.go`, `session_password_only.go`, `screenlock/store_sql.go`, `accounts/{service,admin,store_sql}.go`, wiring in `app.go`, `apitest.go`. Commit `fix(auth): check session expiry against the manager's clock`.
4. Ceremonies, pending TOTP, token touch: tests; `passkeys.sql`, `auth.sql`, `tokens.sql`, `passkey.go`, `passkey_store_sql.go`, `totp.go`, `totp_store_sql.go`, `enrolment.go`, `token_store_sql.go`. Commit `fix(auth): ceremony, enrolment and token stamps follow the manager's clock`.
5. Backlog 2.163 done. Commit `docs: backlog 2.163 done`.
