-- Rollout links, pairing codes and the devices a link enrolled (backlog
-- 3.137b, migration 00154). A link is "open" while it is not revoked, not
-- expired and below its device limit; every public path asks the database
-- for that judgement, as of the manager's time (now): the expiries are
-- written from the manager's clock, so they are checked against it, never
-- against the database's now() (backlog 2.165).

-- name: CreateRolloutLink :one
INSERT INTO rollout_links (id, org_id, name, display_name, zone_id, tags, needs_approval, allow_probing, max_devices, expires_at, created_by)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(display_name), sqlc.arg(zone_id), sqlc.arg(tags), sqlc.arg(needs_approval),
        sqlc.arg(allow_probing), sqlc.arg(max_devices), sqlc.arg(expires_at), sqlc.narg(created_by))
RETURNING *;

-- name: ListRolloutLinks :many
-- The Agents page's links, newest first, each with its zone's name and the
-- number of its devices waiting for approval.
SELECT sqlc.embed(l), z.name AS zone_name,
       (SELECT count(*) FROM rollout_devices d
        WHERE d.org_id = l.org_id AND d.link_id = l.id AND d.approved_at IS NULL)::integer AS waiting
FROM rollout_links l
JOIN zones z ON z.org_id = l.org_id AND z.id = l.zone_id
WHERE l.org_id = sqlc.arg(org_id)
ORDER BY l.created_at DESC, l.id;

-- name: GetRolloutLink :one
SELECT sqlc.embed(l), z.name AS zone_name,
       (SELECT count(*) FROM rollout_devices d
        WHERE d.org_id = l.org_id AND d.link_id = l.id AND d.approved_at IS NULL)::integer AS waiting
FROM rollout_links l
JOIN zones z ON z.org_id = l.org_id AND z.id = l.zone_id
WHERE l.org_id = sqlc.arg(org_id) AND l.id = sqlc.arg(id);

-- name: GetOpenRolloutLink :one
-- The public page's read, org-unscoped (the link id is the token's public
-- half, its MAC already checked): no row unless the link is open.
SELECT id, org_id, display_name, allow_probing FROM rollout_links
WHERE id = sqlc.arg(id) AND revoked_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz AND devices_enrolled < max_devices;

-- name: RevokeRolloutLink :one
UPDATE rollout_links SET revoked_at = now(), revoked_by = sqlc.narg(revoked_by)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND revoked_at IS NULL
RETURNING *;

-- name: DeleteRolloutLinkUnusedTokens :execrows
-- A revoked link's enrolment tokens still unused, and its pairing codes.
DELETE FROM agent_enrollments
WHERE org_id = sqlc.arg(org_id) AND rollout_link_id = sqlc.arg(link_id) AND used_at IS NULL;

-- name: DeleteRolloutLinkPairings :execrows
DELETE FROM rollout_pairings WHERE org_id = sqlc.arg(org_id) AND link_id = sqlc.arg(link_id);

-- name: LockRolloutLink :one
-- The claim's read of the link it enrols through, locked until the claim
-- commits, with the database's judgement of whether it is open at now.
SELECT sqlc.embed(l), (l.revoked_at IS NULL AND l.expires_at > sqlc.arg(now)::timestamptz AND l.devices_enrolled < l.max_devices)::boolean AS open
FROM rollout_links l
WHERE l.org_id = sqlc.arg(org_id) AND l.id = sqlc.arg(id)
FOR UPDATE;

-- name: ConsumeRolloutLinkSlot :execrows
-- One device slot, taken by a conditional UPDATE: 0 rows means the link is
-- revoked, expired or full.
UPDATE rollout_links SET devices_enrolled = devices_enrolled + 1
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
  AND revoked_at IS NULL AND expires_at > sqlc.arg(now)::timestamptz AND devices_enrolled < max_devices;

-- name: CreateRolloutPairing :exec
INSERT INTO rollout_pairings (id, org_id, link_id, code_hash, expires_at)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(link_id), sqlc.arg(code_hash), sqlc.arg(expires_at));

-- name: DeleteStaleRolloutPairings :exec
-- A link's codes that expired or were used more than a day ago; minting a
-- code clears them, so the table holds about a day of a link's visitors.
DELETE FROM rollout_pairings
WHERE org_id = sqlc.arg(org_id) AND link_id = sqlc.arg(link_id) AND expires_at < now() - interval '1 day';

-- name: PreviewRolloutPairing :one
-- An unused, unexpired code of an open link, org-unscoped (the code is the
-- credential). Nothing is consumed.
SELECT p.org_id, p.link_id, p.expires_at, l.display_name, l.allow_probing
FROM rollout_pairings p
JOIN rollout_links l ON l.org_id = p.org_id AND l.id = p.link_id
WHERE p.code_hash = sqlc.arg(code_hash) AND p.used_at IS NULL AND p.expires_at > sqlc.arg(now)::timestamptz
  AND l.revoked_at IS NULL AND l.expires_at > sqlc.arg(now)::timestamptz AND l.devices_enrolled < l.max_devices;

-- name: ConsumeRolloutPairing :one
-- The exchange's use of a code, in the organization the preview named: the
-- conditional UPDATE is what makes the code single-use under concurrent
-- exchanges.
UPDATE rollout_pairings p SET used_at = now()
FROM rollout_links l
WHERE l.org_id = p.org_id AND l.id = p.link_id
  AND p.org_id = sqlc.arg(org_id) AND p.code_hash = sqlc.arg(code_hash)
  AND p.used_at IS NULL AND p.expires_at > sqlc.arg(now)::timestamptz
  AND l.revoked_at IS NULL AND l.expires_at > sqlc.arg(now)::timestamptz AND l.devices_enrolled < l.max_devices
RETURNING p.link_id, l.zone_id, l.display_name, l.allow_probing;

-- name: InsertRolloutDevice :exec
INSERT INTO rollout_devices (org_id, host_id, link_id, approved_at)
VALUES (sqlc.arg(org_id), sqlc.arg(host_id), sqlc.arg(link_id),
        CASE WHEN sqlc.arg(approved)::boolean THEN now() END);

-- name: HostNamesWithPrefix :many
-- The organization's host names equal to name or starting with name-, for
-- picking a free name for a device (name holds only [a-z0-9.-], so LIKE
-- needs no escaping).
SELECT name FROM hosts
WHERE org_id = sqlc.arg(org_id) AND (name = sqlc.arg(name)::text OR name LIKE sqlc.arg(name)::text || '-%');

-- name: ListWaitingRolloutDevices :many
-- The Agents page's waiting list, oldest first: the device's host, the
-- system its agent reported, and the link it came through.
SELECT d.host_id, d.enrolled_at, h.name AS host_name,
       COALESCE(h.facts->>'os', '')::text AS os, COALESCE(h.facts->>'os_version', '')::text AS os_version,
       l.id AS link_id, l.name AS link_name
FROM rollout_devices d
JOIN hosts h ON h.org_id = d.org_id AND h.id = d.host_id
JOIN rollout_links l ON l.org_id = d.org_id AND l.id = d.link_id
WHERE d.org_id = sqlc.arg(org_id) AND d.approved_at IS NULL
ORDER BY d.enrolled_at, d.host_id;

-- name: ApproveRolloutDevice :execrows
UPDATE rollout_devices SET approved_at = now(), approved_by = sqlc.narg(approved_by)
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id) AND approved_at IS NULL;

-- name: LockWaitingRolloutDevice :one
SELECT d.host_id, h.name AS host_name, l.name AS link_name
FROM rollout_devices d
JOIN hosts h ON h.org_id = d.org_id AND h.id = d.host_id
JOIN rollout_links l ON l.org_id = d.org_id AND l.id = d.link_id
WHERE d.org_id = sqlc.arg(org_id) AND d.host_id = sqlc.arg(host_id) AND d.approved_at IS NULL
FOR UPDATE OF d;

-- name: IsWaitingRolloutDevice :one
-- Whether the host is a device waiting for approval: the hosts service
-- refuses its capability edits while it is (fix round 1, finding 4).
SELECT EXISTS (
  SELECT 1 FROM rollout_devices
  WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id) AND approved_at IS NULL
)::boolean AS waiting;
