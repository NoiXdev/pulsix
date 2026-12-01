-- name: CreateMaintenanceWindow :one
INSERT INTO maintenance_windows (id, org_id, name, target_kind, host_id, group_id, monitoring_group_id, cluster_id,
  starts_at, ends_at, cron, duration_seconds, timezone, note, reason, created_by, visibility, public_title, public_text)
VALUES (@id, @org_id, @name, @target_kind, sqlc.narg(host_id), sqlc.narg(group_id), sqlc.narg(monitoring_group_id),
  sqlc.narg(cluster_id), sqlc.narg(starts_at), sqlc.narg(ends_at), sqlc.narg(cron), sqlc.narg(duration_seconds), sqlc.narg(timezone), @note,
  @reason, sqlc.narg(created_by), @visibility, @public_title, @public_text)
RETURNING id;

-- name: GetMaintenanceWindow :one
SELECT w.*, COALESCE(h.name, g.name, m.name, c.name, '')::text AS target_name
FROM maintenance_windows AS w
LEFT JOIN hosts AS h ON h.org_id = w.org_id AND h.id = w.host_id
LEFT JOIN inventory_groups AS g ON g.org_id = w.org_id AND g.id = w.group_id
LEFT JOIN monitoring_groups AS m ON m.org_id = w.org_id AND m.id = w.monitoring_group_id
LEFT JOIN virt_clusters AS c ON c.org_id = w.org_id AND c.id = w.cluster_id
WHERE w.org_id = @org_id AND w.id = @id;

-- name: ListMaintenanceWindows :many
SELECT w.*, COALESCE(h.name, g.name, m.name, c.name, '')::text AS target_name
FROM maintenance_windows AS w
LEFT JOIN hosts AS h ON h.org_id = w.org_id AND h.id = w.host_id
LEFT JOIN inventory_groups AS g ON g.org_id = w.org_id AND g.id = w.group_id
LEFT JOIN monitoring_groups AS m ON m.org_id = w.org_id AND m.id = w.monitoring_group_id
LEFT JOIN virt_clusters AS c ON c.org_id = w.org_id AND c.id = w.cluster_id
WHERE w.org_id = @org_id
ORDER BY w.name;

-- name: UpdateMaintenanceWindow :execrows
UPDATE maintenance_windows SET name = @name, target_kind = @target_kind, host_id = sqlc.narg(host_id),
  group_id = sqlc.narg(group_id), monitoring_group_id = sqlc.narg(monitoring_group_id),
  cluster_id = sqlc.narg(cluster_id),
  starts_at = sqlc.narg(starts_at), ends_at = sqlc.narg(ends_at), cron = sqlc.narg(cron),
  duration_seconds = sqlc.narg(duration_seconds), timezone = sqlc.narg(timezone), note = @note, reason = @reason,
  visibility = @visibility, public_title = @public_title, public_text = @public_text,
  revision = revision + 1, updated_at = now()
WHERE org_id = @org_id AND id = @id AND revision = @revision;

-- name: DeleteMaintenanceWindow :execrows
DELETE FROM maintenance_windows WHERE org_id = @org_id AND id = @id;

-- The status pages windows are announced on (plan 5A-3 R2), by window;
-- all of the organization's, or one window's when window_id is given.
-- name: ListMaintenanceWindowPages :many
SELECT l.window_id, l.page_id, p.name AS page_name
FROM maintenance_window_pages AS l
JOIN status_pages AS p ON p.org_id = l.org_id AND p.id = l.page_id
WHERE l.org_id = @org_id AND (sqlc.narg(window_id)::uuid IS NULL OR l.window_id = sqlc.narg(window_id))
ORDER BY p.name, l.page_id;

-- name: DeleteMaintenanceWindowPages :exec
-- The window's links other than keep_ids; those keep their created_at
-- (status page subscriptions, fix round 1, M2).
DELETE FROM maintenance_window_pages WHERE org_id = @org_id AND window_id = @window_id
  AND NOT (page_id = ANY(COALESCE(@keep_ids::uuid[], '{}')));

-- name: InsertMaintenanceWindowPages :exec
INSERT INTO maintenance_window_pages (org_id, window_id, page_id)
SELECT @org_id, @window_id, unnest(@page_ids::uuid[])
ON CONFLICT (window_id, page_id) DO NOTHING;

-- The public windows announced on one page, with only what the public
-- list needs (plan 5A-3 R8): never the name, note or target. A one-off
-- window that ended by @now is left out here, so ended announcements that
-- are never pruned cost a page nothing (fix round 1, R15).
-- name: ListPublicMaintenanceWindowsForPage :many
SELECT w.id, w.public_title, w.public_text, w.starts_at, w.ends_at, w.cron, w.duration_seconds, w.timezone, l.created_at AS linked_at
FROM maintenance_window_pages AS l
JOIN maintenance_windows AS w ON w.org_id = l.org_id AND w.id = l.window_id
WHERE l.org_id = @org_id AND l.page_id = @page_id AND w.visibility = 'public' AND w.reason = 'maintenance'
  AND (w.cron IS NOT NULL OR w.ends_at > @now::timestamptz);
