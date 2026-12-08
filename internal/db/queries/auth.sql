-- name: CreateSession :exec
-- A session created already MFA-complete is one whose factor was just
-- proven — the passkey login path creates exactly that — so it carries
-- the proof's timestamp from the start (backlog 1.28). Without it a
-- passkey user would never hold a fresh factor and could never reach the
-- account-security actions at all. mfa_at is now, the manager's time, and
-- never the database's now(): the step-up check compares it with the
-- manager's clock (backlog 2.163). The statement itself keeps a pending
-- session's mfa_at NULL, whatever the caller passes.
-- A session created complete is also a completed sign-in, so it stamps
-- users.last_sign_in_at in the same statement (backlog 7.74); a pending one
-- stamps nothing until MarkSessionMFAComplete completes it.
-- password_only marks a session complete on the password alone because the
-- second factor is optional (PULSIX_MFA_OPTIONAL): GetSession reads it as
-- pending once the account has a factor.
WITH new_session AS (
    INSERT INTO sessions (id, user_id, secret_hash, mfa_complete, expires_at, mfa_at, password_only)
    VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(secret_hash), sqlc.arg(mfa_complete), sqlc.arg(expires_at),
        CASE WHEN sqlc.arg(mfa_complete)::boolean THEN sqlc.arg(now)::timestamptz END, sqlc.arg(password_only))
    RETURNING user_id, mfa_complete, password_only
)
-- A password-only session also marks the account
-- (users.password_only_signin_at): its first second factor revokes the
-- account's tokens while the mark is set (TakePasswordOnlySignin). Only an
-- account that has no factor in this statement's snapshot is marked: a
-- factor that committed after the caller checked for one supersedes the
-- session from its first lookup (GetSession's password_superseded), so it
-- mints nothing, and a mark would only make a later first factor (after a
-- second-factor reset) revoke tokens created while the account had a
-- factor (backlog 3.114). A factor still in flight when this statement
-- starts leaves the mark set; the reset drops it (DeleteSecondFactors).
UPDATE users SET last_sign_in_at = now(),
    password_only_signin_at = CASE
        WHEN new_session.password_only
            AND NOT EXISTS (SELECT 1 FROM totp_secrets t WHERE t.user_id = new_session.user_id AND t.confirmed_at IS NOT NULL)
            AND NOT EXISTS (SELECT 1 FROM passkeys pk WHERE pk.user_id = new_session.user_id)
        THEN now()
        ELSE users.password_only_signin_at
    END
FROM new_session
WHERE users.id = new_session.user_id AND new_session.mfa_complete;

-- name: GetSession :one
-- u.disabled_at IS NULL is the backstop for deactivation (Finding 2, Task
-- 10 fix round 1): DeactivateUser also revokes the user's sessions
-- explicitly, but this clause is what makes it impossible for any current
-- or future caller of Sessions.Lookup to forget the check — a disabled
-- user's session simply stops resolving here, the same way an expired or
-- revoked one already does.
-- password_superseded is true for a password-only session (PULSIX_MFA_OPTIONAL)
-- whose account has a second factor now — a confirmed TOTP secret or a
-- passkey. The password stood in for a factor the account did not have; once
-- it has one, the session must prove that factor like any pending session:
-- Sessions.Lookup reads it as not complete and not fresh. It is derived here,
-- on every lookup, so an enrolment in any other session, committed at any
-- moment after this session was opened or refreshed, takes effect on this
-- session's very next request.
-- now is the manager's time, not the database's now(): expires_at is written
-- from the manager's clock (Sessions.Create), so it is checked against that
-- clock too, as the token lookups do (backlog 2.163). Every query below that
-- asks whether a session is live takes now for the same reason.
SELECT s.*, u.instance_admin, u.must_change_password,
    (s.password_only AND (
        EXISTS (SELECT 1 FROM totp_secrets t WHERE t.user_id = s.user_id AND t.confirmed_at IS NOT NULL)
        OR EXISTS (SELECT 1 FROM passkeys pk WHERE pk.user_id = s.user_id)
    ))::boolean AS password_superseded
FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.id = sqlc.arg(id) AND s.revoked_at IS NULL AND s.expires_at > sqlc.arg(now)::timestamptz AND u.disabled_at IS NULL;

-- name: MarkSessionMFAComplete :execrows
-- :execrows, not :exec — completing the second factor is a security state
-- change, and an id that matches nothing must reach the caller as a
-- failure rather than as a silent success (backlog 1.26).
-- mfa_at is stamped on every call, not only the first: the same endpoints
-- that complete a pending session are what an already-complete one
-- re-proves its factor through, and that re-proof is the whole point of
-- the freshness window (backlog 1.28). The stamp is the manager's time
-- (now), not the database's now(): the step-up check compares it with the
-- manager's clock (backlog 2.163).
-- secret_hash is replaced too (backlog 7.19): the cookie a session had
-- before its second factor must not be the one that carries it afterwards.
-- last_sign_in_at is stamped only when the session was not yet complete
-- (backlog 7.74): a step-up re-proves the factor on a session that already
-- signed in and must not read as a new sign-in. The CTE reads the row as it
-- was before this statement's own update, and locks it (backlog 7.82): a
-- concurrent completion of the same session makes this one wait, then read
-- the session as complete and stamp nothing. The update names the row
-- through the CTE so the lock is taken first; left to itself the update ran
-- first, and the CTE's FOR UPDATE then skipped a row this statement had
-- already changed and read nothing at all.
-- A password-only session that a factor has superseded (GetSession's
-- password_superseded, PULSIX_MFA_OPTIONAL) reads as not yet complete here
-- when stamp_superseded is true: proving the factor (a verify) completes the
-- sign-in, so it stamps (backlog 3.113). Enrolling the account's first factor
-- from such a session passes false: it completes the session but is no
-- sign-in, which the password sign-in already stamped.
-- A revoked or expired session matches nothing (backlog 7.109): an
-- administrator's second-factor reset revokes every session of the account,
-- and a request that resolved its session before the reset must not be able
-- to complete it afterwards. The predicate sits in the locking CTE, so a
-- revocation that commits while this statement waits for the row lock is
-- seen: the row is re-read and no longer qualifies.
WITH previous AS (
    SELECT s.id, s.user_id,
        (s.mfa_complete AND NOT (sqlc.arg(stamp_superseded)::boolean AND s.password_only AND (
            EXISTS (SELECT 1 FROM totp_secrets t WHERE t.user_id = s.user_id AND t.confirmed_at IS NOT NULL)
            OR EXISTS (SELECT 1 FROM passkeys pk WHERE pk.user_id = s.user_id)))) AS mfa_complete
    FROM sessions s
    WHERE s.id = sqlc.arg(id) AND s.revoked_at IS NULL AND s.expires_at > sqlc.arg(now)::timestamptz
    FOR UPDATE
), stamp AS (
    UPDATE users SET last_sign_in_at = now()
    WHERE users.id IN (SELECT user_id FROM previous WHERE NOT mfa_complete)
)
-- password_only is cleared: a factor was just proven, so the session no
-- longer rests on the password alone (PULSIX_MFA_OPTIONAL).
UPDATE sessions SET mfa_complete = true, mfa_at = sqlc.arg(now)::timestamptz, secret_hash = sqlc.arg(secret_hash), password_only = false
WHERE sessions.id = (SELECT previous.id FROM previous);

-- name: RefreshPasswordProof :execrows
-- The password step-up of PULSIX_MFA_OPTIONAL (POST /auth/password/reauth):
-- a complete session of an account without a second factor re-proves its
-- password, which stands in for the factor. It refreshes mfa_at and replaces
-- the secret like MarkSessionMFAComplete, and keeps the session
-- password-only; now is the manager's time, as there. The account's lack
-- of a factor is checked in this same statement, so a factor that is
-- visible when it runs refuses it (zero rows) and nothing is refreshed; one
-- that commits afterwards supersedes the session through GetSession's
-- password_superseded. A revoked or expired session, or a pending one,
-- matches nothing as well.
UPDATE sessions s SET mfa_at = sqlc.arg(now)::timestamptz, secret_hash = sqlc.arg(secret_hash), password_only = true
WHERE s.id = sqlc.arg(id) AND s.revoked_at IS NULL AND s.expires_at > sqlc.arg(now)::timestamptz AND s.mfa_complete
  AND NOT EXISTS (SELECT 1 FROM totp_secrets t WHERE t.user_id = s.user_id AND t.confirmed_at IS NOT NULL)
  AND NOT EXISTS (SELECT 1 FROM passkeys pk WHERE pk.user_id = s.user_id);

-- name: LockUserForEnrolment :one
-- Finishing a second-factor enrolment takes the account row in key-share
-- mode first (backlog 7.109). An administrator's second-factor reset takes
-- the same row FOR UPDATE (LockAccount) before it deletes the factors and
-- revokes the sessions, so the two serialise on it: an enrolment that holds
-- the lock commits before the reset starts, and the reset then removes what
-- it wrote; one that waits sees the reset's revocation when it checks its
-- session next, in a statement of its own (GetSession), and refuses.
-- KEY SHARE, not SHARE (fix round 1): completing a pending session updates
-- this row (MarkSessionMFAComplete's last_sign_in_at stamp), which SHARE
-- held by a second enrolment of the same account blocks, so two concurrent
-- finishes deadlocked. KEY SHARE conflicts with FOR UPDATE only, not with
-- an update of a non-key column.
-- A passkey login takes it the same way before it opens its session, and
-- re-checks its credential in a statement of its own afterwards
-- (Sessions.LockAccount, backlog 7.109 variant b).
SELECT id FROM users WHERE id = $1 FOR KEY SHARE;

-- name: LockUserForFactorRemoval :one
-- The owner's removal of a second factor (deleting a passkey, disabling
-- TOTP) takes the account row FOR UPDATE before its last-factor check and
-- its delete (backlog 7.116). FOR UPDATE, not KEY SHARE: two key-share
-- locks do not conflict, so a removal holding one would run alongside a
-- passkey login holding one too (LockUserForEnrolment), and the login could
-- re-read the credential just before the delete commits and open a session
-- for a passkey the owner has just removed. FOR UPDATE conflicts with the
-- login's key share, and with a second removal, so two concurrent removals
-- of the account's last two factors run one after the other and the second
-- sees what the first removed. It is the lock the administrator's
-- second-factor reset takes, and taking the users row first keeps the order
-- every users/sessions path follows (backlog 7.109).
SELECT id FROM users WHERE id = $1 FOR UPDATE;

-- name: RevokeSession :exec
-- Signing out (and the screen lock's sign-out) also removes the browser
-- push subscriptions the session registered or last confirmed (backlog
-- 4.44c R6), in the same statement.
WITH browsers AS (DELETE FROM push_subscriptions b WHERE b.session_id = $1)
UPDATE sessions s SET revoked_at = now() WHERE s.id = $1;

-- name: RevokeReplacedSession :execrows
-- Ends the session a renewal replaces (backlog 3.94), and only while it is
-- still live, unlocked and the account's own: zero rows means there is
-- nothing to replace. Two renewals of one session race on its row; the
-- second re-checks revoked_at once the first commits and matches nothing,
-- so a session is replaced at most once. A locked session is never
-- replaced: a renewal must not keep a locked screen's session alive.
UPDATE sessions SET revoked_at = now()
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id) AND revoked_at IS NULL
  AND expires_at > sqlc.arg(now)::timestamptz AND locked_at IS NULL;

-- name: DeleteExpiredSessions :execrows
-- The auth reaper's session pass (backlog 1.21, auth.Reaper). GetSession's
-- expires_at > now clause already makes an expired row unauthenticated
-- at read time — the reaper exists to bound the table's growth, not for
-- correctness — so a row is retained for a 7-day grace past its expiry
-- (auth.SessionRetentionGrace: a fixed forensic window, not a security
-- margin). revoked_at plays no role: an early revoke does not earn an
-- earlier deletion, the natural expiry bounds the row's life at
-- created + SessionTTL + SessionRetentionGrace. expired_before arrives as
-- now - SessionRetentionGrace, computed by the reaper from its own
-- injected clock so the predicate (and its boundary) is testable.
DELETE FROM sessions WHERE expires_at < @expired_before::timestamptz;

-- name: DeleteExpiredResetTokens :execrows
-- The auth reaper's password reset link pass (backlog 7.74). A link stops
-- working at expires_at whether it was used or not, so the row only bounds
-- the table's growth from then on; it keeps the sessions' 7-day grace
-- (auth.SessionRetentionGrace) for the same forensic reason, and
-- expired_before arrives as now - SessionRetentionGrace.
DELETE FROM password_reset_tokens WHERE expires_at < @expired_before::timestamptz;

-- name: UpsertTOTPSecret :exec
-- The enrolling secret goes into the pending columns; a confirmed secret
-- already in secret_sealed is left exactly as it is, so an abandoned
-- re-enrolment takes nothing away (backlog 1.27). A first enrolment has
-- nothing to keep: the same bytes seed secret_sealed too, and
-- confirmed_at stays NULL, which is what makes it unusable until
-- PromoteTOTPSecret runs.
-- pending_created_at is now, the manager's time: the reaper sweeps it with a
-- cutoff from the manager's clock (ClearAbandonedTOTPEnrolments, backlog
-- 2.163).
INSERT INTO totp_secrets (user_id, secret_sealed, pending_secret_sealed, pending_created_at)
VALUES (sqlc.arg(user_id), sqlc.arg(secret_sealed), sqlc.arg(secret_sealed), sqlc.arg(now)::timestamptz)
ON CONFLICT (user_id) DO UPDATE
SET pending_secret_sealed = EXCLUDED.pending_secret_sealed,
    pending_created_at = EXCLUDED.pending_created_at,
    -- A row that was never confirmed carries no factor worth keeping, so
    -- its stale secret_sealed follows the pending one; a confirmed row's
    -- does not move until the new secret is proven.
    secret_sealed = CASE WHEN totp_secrets.confirmed_at IS NULL THEN EXCLUDED.pending_secret_sealed ELSE totp_secrets.secret_sealed END;

-- name: GetTOTPSecret :one
SELECT * FROM totp_secrets WHERE user_id = $1;

-- name: ConfirmTOTP :execrows
-- Promotes the pending secret to the confirmed one. last_used_step is
-- deliberately NOT reset: the code that just proved this secret claimed
-- its step, and the step counter is secret-independent — resetting it
-- would let that very code be replayed as a login within the same window.
-- 0 rows means there was nothing in flight to confirm.
UPDATE totp_secrets
SET secret_sealed = pending_secret_sealed,
    confirmed_at = now(),
    pending_secret_sealed = NULL,
    pending_created_at = NULL
WHERE user_id = $1 AND pending_secret_sealed IS NOT NULL;

-- name: SetTOTPLastStep :execrows
UPDATE totp_secrets SET last_used_step = $2 WHERE user_id = $1 AND last_used_step < $2;

-- name: ClaimFactorAttempt :execrows
-- Backlog 7.26: spends one second-factor attempt before the code is
-- checked, unless the account is locked. SQLTOTPStore.ClaimFactorAttempt
-- carries the whole argument.
UPDATE totp_secrets
SET failed_factor_attempts = failed_factor_attempts + 1,
    factor_locked_until = CASE
        WHEN failed_factor_attempts + 1 >= sqlc.arg(free_attempts)::int
        THEN sqlc.arg(now)::timestamptz + interval '1 second' * LEAST(
            sqlc.arg(base_secs)::float8 * power(2, LEAST(failed_factor_attempts + 1 - sqlc.arg(free_attempts)::int, 30)),
            sqlc.arg(max_secs)::float8)
        ELSE factor_locked_until
    END
WHERE user_id = sqlc.arg(user_id)
  AND (factor_locked_until IS NULL OR factor_locked_until <= sqlc.arg(now)::timestamptz);

-- name: ClearFactorAttempts :exec
UPDATE totp_secrets SET failed_factor_attempts = 0, factor_locked_until = NULL WHERE user_id = $1;

-- name: DeleteTOTP :exec
DELETE FROM totp_secrets WHERE user_id = $1;

-- name: ReplaceRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = $1;

-- name: InsertRecoveryCode :exec
INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1, $2);

-- name: UseRecoveryCode :execrows
UPDATE recovery_codes SET used_at = now() WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL;

-- name: CountUnusedRecoveryCodes :one
-- Backlog 1.19/1.34: how many codes the account still has. Spent codes
-- are kept rather than deleted (UseRecoveryCode stamps used_at), so the
-- count must exclude them explicitly — a row's existence is not evidence
-- it can still be redeemed.
SELECT count(*) FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL;

-- name: ClearAbandonedTOTPEnrolments :execrows
-- Backlog 1.35: a re-enrolment that was begun and never finished leaves a
-- sealed pending secret behind for good. Only the pending pair is cleared
-- — secret_sealed and confirmed_at are the factor the account is actually
-- using, and they live on the same row. Strictly less than the cutoff, so
-- a row aged exactly to it survives, matching the ceremony sweep.
UPDATE totp_secrets
SET pending_secret_sealed = NULL, pending_created_at = NULL
WHERE pending_created_at IS NOT NULL AND pending_created_at < @started_before::timestamptz;

-- name: LockSession :execrows
-- Locks one live, unlocked session (backlog 3.93). Revoked, expired and
-- already-locked sessions are untouched, so zero rows means there was nothing
-- to lock. unlock_failures restarts at zero for the new lock.
UPDATE sessions SET locked_at = now(), unlock_failures = 0
WHERE id = sqlc.arg(id) AND revoked_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz AND locked_at IS NULL;

-- name: ClaimUnlockAttempt :one
-- Counts one unlock attempt and returns the new count. The check and the
-- increment are one statement, so concurrent wrong PINs can never push the
-- count past 5. No row: the session is not locked or has used all its
-- attempts.
UPDATE sessions SET unlock_failures = unlock_failures + 1
WHERE id = sqlc.arg(id) AND locked_at IS NOT NULL AND unlock_failures < 5
  AND revoked_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz
RETURNING unlock_failures;

-- name: UnlockSession :execrows
UPDATE sessions SET locked_at = NULL, unlock_failures = 0
WHERE id = $1 AND locked_at IS NOT NULL;

-- name: GetLockPIN :one
SELECT lock_pin_hash, lock_pin_digits, lock_pin_prompted_at FROM users WHERE id = @user_id;

-- name: SetLockPIN :exec
UPDATE users SET lock_pin_hash = @lock_pin_hash, lock_pin_digits = @lock_pin_digits, lock_pin_prompted_at = now() WHERE id = @user_id;

-- name: RemoveLockPIN :exec
-- The owner removes the PIN; prompted_at stays, so the offer does not return.
UPDATE users SET lock_pin_hash = NULL, lock_pin_digits = NULL WHERE id = @user_id;

-- name: ClearLockPIN :exec
-- The administrator's reset: the PIN and the "already offered" mark both go.
UPDATE users SET lock_pin_hash = NULL, lock_pin_digits = NULL, lock_pin_prompted_at = NULL WHERE id = @user_id;

-- name: MarkLockPINPrompted :exec
UPDATE users SET lock_pin_prompted_at = now() WHERE id = @user_id;

-- name: HasSecondFactor :one
-- Whether the account has a second factor: a confirmed TOTP secret or a
-- passkey, the same test GetSession's password_superseded applies. An
-- unconfirmed TOTP secret is not a factor. Enrolment runs it under the
-- account's lock to tell an account's first factor from a further one.
SELECT (
    EXISTS (SELECT 1 FROM totp_secrets t WHERE t.user_id = $1 AND t.confirmed_at IS NOT NULL)
    OR EXISTS (SELECT 1 FROM passkeys pk WHERE pk.user_id = $1)
)::boolean AS enrolled;

-- name: TakePasswordOnlySignin :one
-- Clears the account's password-only sign-in mark (CreateSession) and
-- reports whether it was set. The first second factor runs it under the
-- account's exclusive lock and revokes the account's tokens when it was.
WITH previous AS (
    SELECT u.id, u.password_only_signin_at FROM users u WHERE u.id = $1
)
UPDATE users SET password_only_signin_at = NULL
FROM previous
WHERE users.id = previous.id
RETURNING (previous.password_only_signin_at IS NOT NULL)::boolean AS was_marked;
