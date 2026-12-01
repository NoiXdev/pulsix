-- The public side of status pages (plan 5A-2): the page a visitor asks
-- for, and the components' day history the roll-up ticker writes
-- (migration 00161).

-- name: GetPublishedStatusPageBySlug :one
-- The public page by its slug, across organizations (slugs are unique in
-- the installation). An unpublished page is not found, exactly like an
-- unknown one.
SELECT sqlc.embed(p),
       COALESCE((SELECT l.sha256 FROM status_page_logos l WHERE l.org_id = p.org_id AND l.page_id = p.id), '')::text AS logo_hash
FROM status_pages p WHERE p.slug = sqlc.arg(slug) AND p.published;

-- name: GetPublishedStatusPageLogo :one
-- A published page's logo by its slug, across organizations like the page
-- itself (plan 5C-1 R5): an unknown, unpublished or logo-less page has no
-- row.
SELECT l.png FROM status_page_logos l
JOIN status_pages p ON p.org_id = l.org_id AND p.id = l.page_id
WHERE p.slug = sqlc.arg(slug) AND p.published;

-- name: ListStatusRollupComponents :many
-- Every component of every page, across organizations, with its page's
-- time zone: the roll-up's round. Published or not, so the history is
-- ready when a page goes public.
SELECT c.id, c.org_id, c.page_id, c.target_kind, c.host_id, c.group_id, c.check_key, c.item, c.created_at, p.timezone
FROM status_components c
JOIN status_pages p ON p.org_id = c.org_id AND p.id = c.page_id
ORDER BY c.org_id, c.page_id, c.position, c.id;

-- name: ListStatusComponentLastAt :many
-- Where the roll-up last counted each component up to.
SELECT component_id, max(last_at)::timestamptz AS last_at
FROM status_component_days
WHERE org_id = sqlc.arg(org_id) AND component_id = ANY(sqlc.arg(component_ids)::uuid[])
GROUP BY component_id;

-- name: AddStatusComponentSeconds :exec
-- One roll-up step of an organization: seconds added to each component's
-- day, last_at moved forward. A component deleted since the round read it
-- is skipped, and so is one already counted past the instant its step was
-- measured from (@prev_at): another manager wrote that step after this
-- one's lock session died (5A-2 fix round 1, finding 2). Only two truly
-- simultaneous writes can still both count.
INSERT INTO status_component_days (org_id, component_id, day, ok_seconds, warn_seconds, crit_seconds, nodata_seconds, maintenance_seconds, last_at)
SELECT sqlc.arg(org_id)::uuid, u.component_id, u.day, u.ok, u.warn, u.crit, u.nodata, u.maint, u.last_at
FROM (
  -- The unnests in the select list expand in lockstep (equal lengths,
  -- built from one slice); sqlc does not know unnest's multi-argument
  -- form (the shape InsertCheckItems uses). The caller sends each
  -- (component, day) once: DO UPDATE cannot touch a row twice.
  SELECT unnest(sqlc.arg(component_ids)::uuid[]) AS component_id, unnest(sqlc.arg(days)::date[]) AS day,
         unnest(sqlc.arg(ok)::integer[]) AS ok, unnest(sqlc.arg(warn)::integer[]) AS warn,
         unnest(sqlc.arg(crit)::integer[]) AS crit, unnest(sqlc.arg(nodata)::integer[]) AS nodata,
         unnest(sqlc.arg(maint)::integer[]) AS maint, unnest(sqlc.arg(last_at)::timestamptz[]) AS last_at,
         unnest(sqlc.arg(prev_at)::timestamptz[]) AS prev_at
) u
WHERE EXISTS (SELECT 1 FROM status_components c WHERE c.org_id = sqlc.arg(org_id)::uuid AND c.id = u.component_id)
  AND NOT EXISTS (SELECT 1 FROM status_component_days d
                  WHERE d.org_id = sqlc.arg(org_id)::uuid AND d.component_id = u.component_id AND d.last_at > u.prev_at)
ON CONFLICT (component_id, day) DO UPDATE SET
  ok_seconds = status_component_days.ok_seconds + EXCLUDED.ok_seconds,
  warn_seconds = status_component_days.warn_seconds + EXCLUDED.warn_seconds,
  crit_seconds = status_component_days.crit_seconds + EXCLUDED.crit_seconds,
  nodata_seconds = status_component_days.nodata_seconds + EXCLUDED.nodata_seconds,
  maintenance_seconds = status_component_days.maintenance_seconds + EXCLUDED.maintenance_seconds,
  last_at = GREATEST(status_component_days.last_at, EXCLUDED.last_at);

-- name: DeleteOldStatusComponentDays :execrows
-- The roll-up's own pruning, across organizations (plan 5A-2 R13).
DELETE FROM status_component_days WHERE day < sqlc.arg(before)::date;

-- name: ListStatusComponentDays :many
-- The days a public page shows, from @from_day on.
SELECT component_id, day, ok_seconds, warn_seconds, crit_seconds, nodata_seconds, maintenance_seconds
FROM status_component_days
WHERE org_id = sqlc.arg(org_id) AND component_id = ANY(sqlc.arg(component_ids)::uuid[]) AND day >= sqlc.arg(from_day)::date
ORDER BY component_id, day;

-- name: StatusRollupNow :one
-- The database's clock, read once per roll-up round (5A-2 fix round 1,
-- finding 7), the clock created_at is written with too.
SELECT now()::timestamptz AS now;
