-- Browser push (backlog 4.44c): the installation's key pair and
-- reachability (push_installation) and the person's browsers
-- (push_subscriptions, 00159). Every subscription query is keyed by the
-- session's user (plan R4).

-- name: GetPushInstallation :one
SELECT public_key, private_sealed FROM push_installation WHERE id = 1;

-- name: InsertPushInstallation :exec
-- The first manager to start stores its pair; a later or concurrent one
-- stores nothing and reads the stored pair back (plan R2).
INSERT INTO push_installation (id, public_key, private_sealed) VALUES (1, @public_key, @private_sealed)
ON CONFLICT (id) DO NOTHING;

-- name: ReplacePushInstallation :execrows
-- The stored pair no longer opens (the master key changed): the first
-- manager to notice replaces it, unless another one already did
-- (fix round 1, F8).
UPDATE push_installation SET public_key = @public_key, private_sealed = @private_sealed, created_at = now()
WHERE id = 1 AND public_key = @old_public_key;

-- name: DeleteAllPushSubscriptions :exec
-- Every subscription is bound to the replaced public key; people turn
-- push on again.
DELETE FROM push_subscriptions;

-- name: ListPushSubscriptions :many
SELECT id, session_id, browser, system, created_at, last_delivered_at, last_unreachable_at
FROM push_subscriptions WHERE user_id = @user_id ORDER BY created_at, id;

-- name: ListPushTargets :many
-- The person's browsers with their keys, for the test (plan R16).
SELECT id, endpoint, p256dh, auth FROM push_subscriptions WHERE user_id = @user_id ORDER BY created_at, id;

-- name: CountPushSubscriptions :one
SELECT count(*)::int FROM push_subscriptions WHERE user_id = @user_id;

-- name: LockPushSubscriptionByEndpoint :one
SELECT id, user_id, p256dh, auth FROM push_subscriptions WHERE endpoint = @endpoint FOR UPDATE;

-- name: DeletePushSubscriptionByID :execrows
DELETE FROM push_subscriptions WHERE id = @id;

-- name: InsertPushSubscription :execrows
-- Turning push on in a browser nobody had (plan R5): zero rows when a
-- concurrent registration of the same endpoint committed first (fix round
-- 1, F6); the caller then looks again.
INSERT INTO push_subscriptions (id, user_id, session_id, endpoint, p256dh, auth, browser, system)
VALUES (@id, @user_id, @session_id::uuid, @endpoint, @p256dh, @auth, @browser, @system)
ON CONFLICT (endpoint) DO NOTHING;

-- name: RefreshPushSubscription :execrows
-- The owner's own browser, presented again with its keys (a turn-on or a
-- page load's confirmation): it follows the session and is confirmed now
-- (R6, F7).
UPDATE push_subscriptions SET session_id = @session_id::uuid, confirmed_at = now(),
  browser = CASE WHEN sqlc.arg(browser)::text = '' THEN browser ELSE sqlc.arg(browser)::text END,
  system = CASE WHEN sqlc.arg(browser)::text = '' THEN system ELSE sqlc.arg(system)::text END
WHERE id = @id AND user_id = @user_id;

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

-- name: PushSubscriptionUnreached :exec
-- The attempt for this browser did not reach its push service (F2).
UPDATE push_subscriptions SET last_unreachable_at = now() WHERE id = @id;

-- name: ReapUnconfirmedPushSubscriptions :execrows
-- A browser no page load has confirmed since before (fix round 1, F7):
-- nobody signs in there any more, so its notifications stop.
DELETE FROM push_subscriptions WHERE confirmed_at < @before;
