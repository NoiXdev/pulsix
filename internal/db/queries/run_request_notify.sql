-- Run request notifications (backlog 2.117, migration 00146): the
-- organization's setting and the notifier's claims.

-- name: GetRunRequestNotifySettings :one
-- The setting and its rotation's name; pgx.ErrNoRows when none is stored.
SELECT s.rotation_id, COALESCE(r.name, '')::text AS rotation_name,
       s.window_cron, s.window_duration_seconds, s.window_timezone
FROM run_request_notify_settings AS s
LEFT JOIN oncall_rotations AS r ON r.org_id = s.org_id AND r.id = s.rotation_id
WHERE s.org_id = @org_id;

-- name: ListRunRequestNotifyChannels :many
SELECT c.id, c.name, c.kind, c.enabled
FROM run_request_notify_channels AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id
ORDER BY c.name, c.id;

-- name: UpsertRunRequestNotifySettings :exec
INSERT INTO run_request_notify_settings (org_id, rotation_id, window_cron, window_duration_seconds, window_timezone)
VALUES (@org_id, sqlc.narg(rotation_id), sqlc.narg(window_cron), sqlc.narg(window_duration_seconds), sqlc.narg(window_timezone))
ON CONFLICT (org_id) DO UPDATE
SET rotation_id = EXCLUDED.rotation_id, window_cron = EXCLUDED.window_cron,
    window_duration_seconds = EXCLUDED.window_duration_seconds, window_timezone = EXCLUDED.window_timezone,
    updated_at = now();

-- name: DeleteRunRequestNotifyChannels :exec
DELETE FROM run_request_notify_channels WHERE org_id = @org_id;

-- name: InsertRunRequestNotifyChannel :exec
INSERT INTO run_request_notify_channels (org_id, channel_id) VALUES (@org_id, @channel_id);

-- name: ClaimRunRequestsToAnnounce :many
-- The notifier's first scan, across every organization (no org scope: the
-- bypass policy): pending requests not yet announced and not yet expired at
-- now. now is the manager's time: expires_at and decided_at are written
-- from the manager's clock, so every judgement in this file is made on it,
-- never on the database's now() (backlog 2.165).
-- The claim marks them in the same statement, so a request is taken up
-- once however many managers scan; SKIP LOCKED keeps them from waiting on
-- each other or on a decision in flight.
UPDATE run_requests AS r SET notified_waiting_at = now()
WHERE r.id IN (
  SELECT p.id FROM run_requests AS p
  WHERE p.status = 'pending' AND p.notified_waiting_at IS NULL AND p.expires_at > sqlc.arg(now)::timestamptz
  ORDER BY p.created_at
  LIMIT @lim
  FOR UPDATE SKIP LOCKED
)
RETURNING r.org_id, r.id;

-- name: ClaimRunRequestsToClose :many
-- The notifier's second scan: announced requests that ended and were not
-- followed up yet. A rejection is final at once; an approval of a run or a
-- retry only once it stood for settle, because a failed enqueue puts it
-- back to pending (the direct path after a successful approval claims it
-- before that); other kinds never go back. A pending request ends when it
-- expires. status is the end as this statement judges it at now (expired
-- for a pending request past its expiry), so the selection and the status
-- the notifier reports come from one instant (review finding 1).
UPDATE run_requests AS r SET notified_closed_at = now()
WHERE r.id IN (
  SELECT p.id FROM run_requests AS p
  WHERE p.notified_waiting_at IS NOT NULL AND p.notified_closed_at IS NULL
    AND (p.status = 'rejected'
      OR (p.status = 'approved' AND (p.kind NOT IN ('run', 'retry_failed') OR p.decided_at <= sqlc.arg(now)::timestamptz - @settle::interval))
      OR (p.status = 'pending' AND p.expires_at <= sqlc.arg(now)::timestamptz))
  ORDER BY p.expires_at
  LIMIT @lim
  FOR UPDATE SKIP LOCKED
)
RETURNING r.org_id, r.id,
  (CASE WHEN r.status = 'pending' AND r.expires_at <= sqlc.arg(now)::timestamptz THEN 'expired' ELSE r.status END)::text AS status;

-- name: ClaimRunRequestClose :one
-- The direct path after a decision: claims one request's follow-up unless
-- it was claimed already. announced is false for a request that was never
-- announced (nothing to follow up; the claim still marks it).
UPDATE run_requests SET notified_closed_at = now()
WHERE org_id = @org_id AND id = @id AND notified_closed_at IS NULL
RETURNING (notified_waiting_at IS NOT NULL)::boolean AS announced,
  (CASE WHEN status = 'pending' AND expires_at <= sqlc.arg(now)::timestamptz THEN 'expired' ELSE status END)::text AS status;

-- name: LockRunRequestForNotice :one
-- The request's state, read under a share lock the transaction holds to its
-- end: a decision on it waits for the announcement being queued, and an
-- announcement queued after a decision sees it. open is whether it has not
-- expired at now.
SELECT status, (expires_at IS NOT NULL AND expires_at > sqlc.arg(now)::timestamptz)::boolean AS open FROM run_requests
WHERE org_id = @org_id AND id = @id
FOR SHARE;

-- name: RunRequestNoticeNames :one
-- The names a request's message carries: the organization, the template
-- (empty for a repository sync trigger's request or a deleted template),
-- and the requesting and deciding people.
SELECT o.slug AS org_slug, o.name AS org_name,
       COALESCE((SELECT t.name FROM job_templates AS t WHERE t.org_id = o.id AND t.id = sqlc.narg(template_id)::uuid), '')::text AS template_name,
       COALESCE((SELECT u.display_name FROM users AS u WHERE u.id = sqlc.narg(requested_by)::uuid), '')::text AS requested_by_name,
       COALESCE((SELECT u.display_name FROM users AS u WHERE u.id = sqlc.narg(decided_by)::uuid), '')::text AS decided_by_name
FROM organizations AS o
WHERE o.id = @org_id;
