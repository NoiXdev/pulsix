-- Browser push (backlog 4.44c): the installation's key pair and
-- reachability (push_installation) and the person's browsers
-- (push_subscriptions, 00159). Every subscription query is keyed by the
-- session's user (plan R4).

-- name: GetPushInstallation :one
SELECT public_key, private_sealed, last_ok_at, last_unreachable_at FROM push_installation WHERE id = 1;

-- name: InsertPushInstallation :exec
-- The first manager to start stores its pair; a later or concurrent one
-- stores nothing and reads the stored pair back (plan R2).
INSERT INTO push_installation (id, public_key, private_sealed) VALUES (1, @public_key, @private_sealed)
ON CONFLICT (id) DO NOTHING;

-- name: StampPushOK :exec
-- A push service accepted a message (plan R12). Written at most once a
-- minute unless it ends an unreachable spell.
UPDATE push_installation SET last_ok_at = now()
WHERE id = 1 AND (last_ok_at IS NULL OR last_ok_at < now() - interval '1 minute'
                  OR (last_unreachable_at IS NOT NULL AND last_ok_at <= last_unreachable_at));

-- name: StampPushUnreachable :exec
UPDATE push_installation SET last_unreachable_at = now() WHERE id = 1;

-- name: ListPushSubscriptions :many
SELECT id, session_id, browser, system, created_at, last_delivered_at
FROM push_subscriptions WHERE user_id = @user_id ORDER BY created_at, id;

-- name: ListPushTargets :many
-- The person's browsers with their keys, for the test (plan R16).
SELECT id, endpoint, p256dh, auth FROM push_subscriptions WHERE user_id = @user_id ORDER BY created_at, id;

-- name: CountPushSubscriptions :one
SELECT count(*)::int FROM push_subscriptions WHERE user_id = @user_id;

-- name: LockPushSubscriptionByEndpoint :one
SELECT id, user_id FROM push_subscriptions WHERE endpoint = @endpoint FOR UPDATE;

-- name: DeletePushSubscriptionByID :execrows
DELETE FROM push_subscriptions WHERE id = @id;

-- name: UpsertPushSubscription :exec
-- Turning push on (plan R5): the caller's own row for the endpoint gets
-- the browser's current keys and the current session; another person's
-- row was deleted before, in the same transaction.
INSERT INTO push_subscriptions (id, user_id, session_id, endpoint, p256dh, auth, browser, system)
VALUES (@id, @user_id, @session_id::uuid, @endpoint, @p256dh, @auth, @browser, @system)
ON CONFLICT (endpoint) DO UPDATE SET p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth,
  session_id = EXCLUDED.session_id, browser = EXCLUDED.browser, system = EXCLUDED.system
WHERE push_subscriptions.user_id = EXCLUDED.user_id;

-- name: BindPushSubscription :execrows
-- The SPA's confirmation on load (plan R6): the caller's own row follows
-- the current session.
UPDATE push_subscriptions SET session_id = @session_id::uuid WHERE endpoint = @endpoint AND user_id = @user_id;

-- name: DeleteForeignPushSubscription :execrows
-- The same confirmation: a row of another person for this browser goes,
-- since someone else uses the browser now.
DELETE FROM push_subscriptions WHERE endpoint = @endpoint AND user_id <> @user_id;

-- name: DeleteOwnPushSubscription :execrows
DELETE FROM push_subscriptions WHERE id = @id AND user_id = @user_id;

-- name: MovePushSubscriptionsToSession :exec
-- A renewal (backlog 3.94) replaces the session; its browsers follow.
UPDATE push_subscriptions SET session_id = @new_session::uuid WHERE session_id = @old_session::uuid;

-- name: ListPushSubscriptionsForUsers :many
-- The pass's fan-out: every browser of the recipients (plan R7).
SELECT id, user_id FROM push_subscriptions WHERE user_id = ANY(@user_ids::uuid[]) ORDER BY user_id, created_at, id;

-- name: PushSubscriptionDelivered :exec
UPDATE push_subscriptions SET last_delivered_at = now() WHERE id = @id;
