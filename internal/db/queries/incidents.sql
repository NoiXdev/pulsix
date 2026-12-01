-- Incidents on status pages (backlog 5.6, plan 5B).

-- name: CreateIncident :exec
INSERT INTO incidents (id, org_id, title, status, impact, alert_id, created_by, created_at, updated_at, resolved_at)
VALUES (@id, @org_id, @title, @status, @impact, sqlc.narg(alert_id), sqlc.narg(created_by), @created_at, @created_at,
  CASE WHEN @status = 'resolved' THEN @created_at::timestamptz END);

-- name: GetIncident :one
SELECT * FROM incidents WHERE org_id = @org_id AND id = @id;

-- name: LockIncident :one
SELECT id FROM incidents WHERE org_id = @org_id AND id = @id FOR UPDATE;

-- The admin list (plan 5B R16): open first, then newest first; filtered
-- by a page and by a status ('open' is every status but resolved).
-- name: ListIncidents :many
SELECT * FROM incidents AS i
WHERE i.org_id = @org_id
  AND (sqlc.narg(page_id)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM incident_pages AS l WHERE l.org_id = i.org_id AND l.incident_id = i.id AND l.page_id = sqlc.narg(page_id)))
  AND (sqlc.narg(status)::text IS NULL
    OR (sqlc.narg(status) = 'open' AND i.status <> 'resolved')
    OR i.status = sqlc.narg(status))
ORDER BY (i.status = 'resolved'), i.created_at DESC, i.id DESC
LIMIT @max_rows;

-- name: UpdateIncident :execrows
UPDATE incidents SET title = @title, impact = @impact, updated_at = @updated_at
WHERE org_id = @org_id AND id = @id;

-- The newest update decides the status (plan 5B R3).
-- name: SetIncidentStatus :exec
UPDATE incidents SET status = @status, resolved_at = sqlc.narg(resolved_at), updated_at = @updated_at
WHERE org_id = @org_id AND id = @id;

-- name: DeleteIncident :execrows
DELETE FROM incidents WHERE org_id = @org_id AND id = @id;

-- name: InsertIncidentUpdate :exec
INSERT INTO incident_updates (id, org_id, incident_id, status, body, created_at, created_by)
VALUES (@id, @org_id, @incident_id, @status, @body, @created_at, sqlc.narg(created_by));

-- name: EditIncidentUpdate :execrows
UPDATE incident_updates SET body = @body, edited_at = @edited_at, edited_by = sqlc.narg(edited_by)
WHERE org_id = @org_id AND incident_id = @incident_id AND id = @id;

-- name: DeleteIncidentUpdate :execrows
DELETE FROM incident_updates WHERE org_id = @org_id AND incident_id = @incident_id AND id = @id;

-- Updates of the given incidents, oldest first per incident.
-- name: ListIncidentUpdates :many
SELECT * FROM incident_updates
WHERE org_id = @org_id AND incident_id = ANY(@incident_ids::uuid[])
ORDER BY incident_id, created_at, id;

-- name: ListIncidentPages :many
SELECT l.incident_id, l.page_id, p.name AS page_name
FROM incident_pages AS l
JOIN status_pages AS p ON p.org_id = l.org_id AND p.id = l.page_id
WHERE l.org_id = @org_id AND l.incident_id = ANY(@incident_ids::uuid[])
ORDER BY lower(p.name), p.id;

-- name: DeleteIncidentPages :exec
DELETE FROM incident_pages WHERE org_id = @org_id AND incident_id = @incident_id;

-- name: InsertIncidentPages :exec
INSERT INTO incident_pages (org_id, incident_id, page_id)
SELECT @org_id, @incident_id, unnest(@page_ids::uuid[]);

-- The affected components, in page and component order.
-- name: ListIncidentComponents :many
SELECT l.incident_id, c.id AS component_id, c.page_id, c.display_name
FROM incident_components AS l
JOIN status_components AS c ON c.org_id = l.org_id AND c.id = l.component_id
JOIN status_pages AS p ON p.org_id = c.org_id AND p.id = c.page_id
WHERE l.org_id = @org_id AND l.incident_id = ANY(@incident_ids::uuid[])
ORDER BY lower(p.name), p.id, c.position, c.id;

-- name: DeleteIncidentComponents :exec
DELETE FROM incident_components WHERE org_id = @org_id AND incident_id = @incident_id;

-- name: InsertIncidentComponents :exec
INSERT INTO incident_components (org_id, incident_id, component_id)
SELECT @org_id, @incident_id, unnest(@component_ids::uuid[]);

-- The page each of the given components sits on (the service's rule that
-- an affected component is on one of the incident's pages).
-- name: ListComponentPages :many
SELECT id, page_id FROM status_components WHERE org_id = @org_id AND id = ANY(@ids::uuid[]);

-- Suggestions (plan 5B R8): the components whose target is one of the
-- hosts (a host or a check component) or one of the groups, in page
-- order.
-- name: ListComponentsForTargets :many
SELECT c.id, c.page_id
FROM status_components AS c
JOIN status_pages AS p ON p.org_id = c.org_id AND p.id = c.page_id
WHERE c.org_id = @org_id AND (c.host_id = ANY(@host_ids::uuid[]) OR c.group_id = ANY(@group_ids::uuid[]))
ORDER BY lower(p.name), p.id, c.position, c.id;

-- name: GetAlertHost :one
SELECT host_id FROM alerts WHERE org_id = @org_id AND id = @id;

-- The public page (plan 5B R9, R11, R12): the page's open incidents and
-- those resolved since @since, with only what a visitor sees.
-- name: ListPageIncidents :many
SELECT i.id, i.title, i.status, i.impact, i.created_at, i.resolved_at
FROM incidents AS i
JOIN incident_pages AS l ON l.org_id = i.org_id AND l.incident_id = i.id
WHERE i.org_id = @org_id AND l.page_id = @page_id AND (i.resolved_at IS NULL OR i.resolved_at >= @since)
ORDER BY i.created_at DESC, i.id DESC;

-- Incidents affecting the page's components whose open time may reach
-- into the shown history (resolved since @since or still open), with
-- the component they affect.
-- name: ListPageComponentIncidents :many
SELECT l.incident_id, l.component_id, i.title, i.resolved_at
FROM incident_components AS l
JOIN status_components AS c ON c.org_id = l.org_id AND c.id = l.component_id
JOIN incidents AS i ON i.org_id = l.org_id AND i.id = l.incident_id
WHERE l.org_id = @org_id AND c.page_id = @page_id AND (i.resolved_at IS NULL OR i.resolved_at >= @since)
ORDER BY i.created_at, i.id;
