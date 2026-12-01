-- Status pages, their sections and components (backlog 5.1, 5.3, 5.4;
-- migration 00160; internal/statuspages). Every write that renumbers or
-- counts runs in a transaction that first locks the page (LockStatusPage),
-- so two editors cannot interleave positions or pass a limit together.

-- name: CreateStatusPage :one
INSERT INTO status_pages (id, org_id, slug, name, description, language, timezone)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(slug), sqlc.arg(name), sqlc.arg(description), sqlc.arg(language), sqlc.arg(timezone))
RETURNING *;

-- name: LockStatusPagesOfOrg :exec
-- Serialises page creates of one organization until the transaction ends,
-- so two creates cannot both pass the page limit (fix round 1, finding 7).
SELECT pg_advisory_xact_lock(hashtextextended('statuspages:' || sqlc.arg(org_id)::uuid::text, 0));

-- name: CountStatusPages :one
SELECT count(*)::integer FROM status_pages WHERE org_id = sqlc.arg(org_id);

-- name: ListStatusPages :many
SELECT sqlc.embed(p),
       (SELECT count(*) FROM status_components c WHERE c.org_id = p.org_id AND c.page_id = p.id)::integer AS component_count,
       COALESCE((SELECT l.sha256 FROM status_page_logos l WHERE l.org_id = p.org_id AND l.page_id = p.id), '')::text AS logo_hash
FROM status_pages p
WHERE p.org_id = sqlc.arg(org_id)
ORDER BY lower(p.name), p.id;

-- name: GetStatusPage :one
SELECT sqlc.embed(p),
       (SELECT count(*) FROM status_components c WHERE c.org_id = p.org_id AND c.page_id = p.id)::integer AS component_count,
       COALESCE((SELECT l.sha256 FROM status_page_logos l WHERE l.org_id = p.org_id AND l.page_id = p.id), '')::text AS logo_hash
FROM status_pages p
WHERE p.org_id = sqlc.arg(org_id) AND p.id = sqlc.arg(id);

-- name: LockStatusPage :one
SELECT id FROM status_pages WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) FOR UPDATE;

-- name: UpdateStatusPage :one
UPDATE status_pages SET slug = sqlc.arg(slug), name = sqlc.arg(name), description = sqlc.arg(description),
  published = sqlc.arg(published), language = sqlc.arg(language), timezone = sqlc.arg(timezone), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: UpdateStatusPageAppearance :execrows
-- The theme settings of a page (plan 5C-1 R11); the general settings stay.
UPDATE status_pages SET accent_color = sqlc.arg(accent_color), labels = sqlc.arg(labels),
  indexable = sqlc.arg(indexable), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: TouchStatusPage :execrows
UPDATE status_pages SET updated_at = now() WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: UpsertStatusPageLogo :exec
-- A page's logo, already re-encoded to PNG (plan 5C-1 R2, R3).
INSERT INTO status_page_logos (org_id, page_id, png, sha256, width, height)
VALUES (sqlc.arg(org_id), sqlc.arg(page_id), sqlc.arg(png), sqlc.arg(sha256), sqlc.arg(width), sqlc.arg(height))
ON CONFLICT (page_id) DO UPDATE SET png = EXCLUDED.png, sha256 = EXCLUDED.sha256,
  width = EXCLUDED.width, height = EXCLUDED.height, updated_at = now();

-- name: DeleteStatusPageLogo :execrows
DELETE FROM status_page_logos WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: GetStatusPageLogo :one
SELECT png, sha256, width, height FROM status_page_logos WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: DeleteStatusPage :execrows
DELETE FROM status_pages WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: CreateStatusSection :one
-- A new section goes last.
INSERT INTO status_page_sections (id, org_id, page_id, title, position)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(page_id), sqlc.arg(title),
  (SELECT COALESCE(max(s.position), -1) + 1 FROM status_page_sections s WHERE s.org_id = sqlc.arg(org_id) AND s.page_id = sqlc.arg(page_id)))
RETURNING *;

-- name: CountStatusSections :one
SELECT count(*)::integer FROM status_page_sections WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: ListStatusSections :many
SELECT * FROM status_page_sections
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id)
ORDER BY position, created_at, id;

-- name: UpdateStatusSection :one
UPDATE status_page_sections SET title = sqlc.arg(title)
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteStatusSection :execrows
DELETE FROM status_page_sections WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id);

-- name: SetStatusSectionPosition :exec
UPDATE status_page_sections SET position = sqlc.arg(position)
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id);

-- name: CreateStatusComponent :one
-- A new component goes last on its page.
INSERT INTO status_components (id, org_id, page_id, section_id, display_name, description, position,
  target_kind, host_id, group_id, check_key, item)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(page_id), sqlc.narg(section_id), sqlc.arg(display_name), sqlc.arg(description),
  (SELECT COALESCE(max(c.position), -1) + 1 FROM status_components c WHERE c.org_id = sqlc.arg(org_id) AND c.page_id = sqlc.arg(page_id)),
  sqlc.arg(target_kind), sqlc.narg(host_id), sqlc.narg(group_id), sqlc.narg(check_key), sqlc.arg(item))
RETURNING id;

-- name: CountStatusComponents :one
SELECT count(*)::integer FROM status_components WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: ListStatusComponents :many
-- A page's components in order, each with its target's names for the
-- admin GUI (never for the public page).
SELECT sqlc.embed(c), COALESCE(h.name, '')::text AS host_name, COALESCE(g.name, '')::text AS group_name
FROM status_components c
LEFT JOIN hosts h ON h.org_id = c.org_id AND h.id = c.host_id
LEFT JOIN monitoring_groups g ON g.org_id = c.org_id AND g.id = c.group_id
WHERE c.org_id = sqlc.arg(org_id) AND c.page_id = sqlc.arg(page_id)
ORDER BY c.position, c.created_at, c.id;

-- name: GetStatusComponent :one
SELECT sqlc.embed(c), COALESCE(h.name, '')::text AS host_name, COALESCE(g.name, '')::text AS group_name
FROM status_components c
LEFT JOIN hosts h ON h.org_id = c.org_id AND h.id = c.host_id
LEFT JOIN monitoring_groups g ON g.org_id = c.org_id AND g.id = c.group_id
WHERE c.org_id = sqlc.arg(org_id) AND c.page_id = sqlc.arg(page_id) AND c.id = sqlc.arg(id);

-- name: UpdateStatusComponent :execrows
UPDATE status_components SET section_id = sqlc.narg(section_id), display_name = sqlc.arg(display_name),
  description = sqlc.arg(description), target_kind = sqlc.arg(target_kind), host_id = sqlc.narg(host_id),
  group_id = sqlc.narg(group_id), check_key = sqlc.narg(check_key), item = sqlc.arg(item), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id);

-- name: DeleteStatusComponent :execrows
DELETE FROM status_components WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id);

-- name: SetStatusComponentPosition :exec
UPDATE status_components SET position = sqlc.arg(position)
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id);

-- name: ListStatusComponentsForHost :many
-- The host page's card: every component on the host, its own or one of
-- its checks, with its page and section.
SELECT sqlc.embed(c), p.name AS page_name, COALESCE(s.title, '')::text AS section_title
FROM status_components c
JOIN status_pages p ON p.org_id = c.org_id AND p.id = c.page_id
LEFT JOIN status_page_sections s ON s.page_id = c.page_id AND s.id = c.section_id
WHERE c.org_id = sqlc.arg(org_id) AND c.host_id = sqlc.arg(host_id)
ORDER BY lower(p.name), p.id, c.position, c.id;

-- name: ListStatusComponentsForGroup :many
SELECT sqlc.embed(c), p.name AS page_name, COALESCE(s.title, '')::text AS section_title
FROM status_components c
JOIN status_pages p ON p.org_id = c.org_id AND p.id = c.page_id
LEFT JOIN status_page_sections s ON s.page_id = c.page_id AND s.id = c.section_id
WHERE c.org_id = sqlc.arg(org_id) AND c.group_id = sqlc.arg(group_id)
ORDER BY lower(p.name), p.id, c.position, c.id;

-- name: GetStatusTargetHost :one
-- A component target's host: its name and kind (only servers count).
SELECT name, kind FROM hosts WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: GetStatusTargetGroup :one
SELECT name FROM monitoring_groups WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: ListStatusHostStates :many
-- The state function's host read: each host's kind and its roll-up state
-- ('' when the host was never evaluated or its roll-up was cleared).
SELECT h.id, h.kind, COALESCE(s.state, '')::text AS state
FROM hosts h
LEFT JOIN check_host_states s ON s.org_id = h.org_id AND s.host_id = h.id
WHERE h.org_id = sqlc.arg(org_id) AND h.id = ANY(sqlc.arg(host_ids)::uuid[]);

-- name: ListStatusCheckStates :many
-- The state function's check read: the evaluated tuples of the given check
-- keys on the given hosts, every metric, that the host roll-up would count
-- too (fix round 1, findings 1 and 2):
-- - only the combined rows (vantage = ''): a per-vantage row says one
--   probing point's view, which the roll-up leaves out (3.77 R7);
-- - no row that went unmeasured after its last judgement
--   (rules.TupleState.UnmeasuredSinceJudged): the check was taken off the
--   host and the rule engine keeps the row standing (backlog 4.42).
SELECT host_id, check_key, item, state FROM check_states
WHERE org_id = sqlc.arg(org_id) AND host_id = ANY(sqlc.arg(host_ids)::uuid[])
  AND check_key = ANY(sqlc.arg(check_keys)::text[])
  AND vantage = ''
  AND NOT (unmeasured_at IS NOT NULL AND unmeasured_at > evaluated_at);
