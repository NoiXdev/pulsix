-- Device notifications (backlog 3.137b, migration 00152): the
-- organization's setting and the notifier's state.

-- name: GetDeviceNotifySettings :one
SELECT s.rotation_id, COALESCE(r.name, '')::text AS rotation_name,
       s.window_cron, s.window_duration_seconds, s.window_timezone
FROM device_notify_settings AS s
LEFT JOIN oncall_rotations AS r ON r.org_id = s.org_id AND r.id = s.rotation_id
WHERE s.org_id = @org_id;

-- name: ListDeviceNotifyChannels :many
SELECT c.id, c.name, c.kind, c.enabled
FROM device_notify_channels AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id
ORDER BY c.name, c.id;

-- name: UpsertDeviceNotifySettings :exec
INSERT INTO device_notify_settings (org_id, rotation_id, window_cron, window_duration_seconds, window_timezone)
VALUES (@org_id, sqlc.narg(rotation_id), sqlc.narg(window_cron), sqlc.narg(window_duration_seconds), sqlc.narg(window_timezone))
ON CONFLICT (org_id) DO UPDATE
SET rotation_id = EXCLUDED.rotation_id, window_cron = EXCLUDED.window_cron,
    window_duration_seconds = EXCLUDED.window_duration_seconds, window_timezone = EXCLUDED.window_timezone,
    updated_at = now();

-- name: DeleteDeviceNotifyChannels :exec
DELETE FROM device_notify_channels WHERE org_id = @org_id;

-- name: InsertDeviceNotifyChannel :exec
INSERT INTO device_notify_channels (org_id, channel_id) VALUES (@org_id, @channel_id);

-- name: DeviceNotifyCandidates :many
-- The organizations a pass looks at, across every organization: those
-- with waiting devices not yet counted, and those whose announcement
-- period is open (an all-clear may be due).
SELECT org_id FROM rollout_devices WHERE approved_at IS NULL AND notified_at IS NULL
UNION
SELECT org_id FROM device_notify_state WHERE open
LIMIT @lim;

-- name: EnsureDeviceNotifyState :exec
INSERT INTO device_notify_state (org_id) VALUES (@org_id) ON CONFLICT (org_id) DO NOTHING;

-- name: LockDeviceNotifyState :one
-- The organization's state for this pass; no row when another manager
-- holds it.
SELECT seq, first_seq, open, announced_at FROM device_notify_state
WHERE org_id = @org_id
FOR UPDATE SKIP LOCKED;

-- name: CountDeviceNotifyWaiting :one
SELECT count(*)::integer AS waiting,
       count(*) FILTER (WHERE notified_at IS NULL)::integer AS unannounced
FROM rollout_devices
WHERE org_id = @org_id AND approved_at IS NULL;

-- name: MarkDevicesAnnounced :exec
UPDATE rollout_devices SET notified_at = now()
WHERE org_id = @org_id AND approved_at IS NULL AND notified_at IS NULL;

-- name: UpdateDeviceNotifyState :exec
UPDATE device_notify_state
SET seq = @seq, first_seq = @first_seq, open = @open, announced_at = sqlc.narg(announced_at)
WHERE org_id = @org_id;

-- name: DeviceNotifyOrgNames :one
SELECT slug, name FROM organizations WHERE id = @org_id;

-- name: ResetDevicesAnnounced :exec
-- A saved setting that newly reaches someone (it reached nobody before)
-- counts the devices still waiting anew, so the next pass announces the
-- backlog (fix round 1 finding 7, fix round 2 finding B).
UPDATE rollout_devices SET notified_at = NULL
WHERE org_id = @org_id AND approved_at IS NULL AND notified_at IS NOT NULL;
