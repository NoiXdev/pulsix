-- Virtualization clusters (backlog 3.133, migration 00140).

-- name: LockVirtOrg :exec
-- Serialises the inventory writes and link passes of one organization.
SELECT pg_advisory_xact_lock(hashtextextended('virt:' || sqlc.arg(org_id)::uuid::text, 0));

-- name: UpsertVirtCluster :one
INSERT INTO virt_clusters (id, org_id, kind, identity, name, standalone, extra)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(kind), sqlc.arg(identity), sqlc.arg(name), sqlc.arg(standalone), sqlc.arg(extra))
ON CONFLICT (org_id, kind, identity) DO UPDATE
  SET name = EXCLUDED.name, standalone = EXCLUDED.standalone, extra = EXCLUDED.extra, updated_at = now()
RETURNING id;

-- name: DeleteVirtNodeGuestsElsewhere :exec
-- A node that joined another cluster leaves its old cluster's guests.
DELETE FROM virt_guests WHERE org_id = sqlc.arg(org_id) AND node_host_id = sqlc.arg(host_id) AND cluster_id <> sqlc.arg(cluster_id);

-- name: UpsertVirtNode :exec
INSERT INTO virt_nodes (host_id, org_id, cluster_id, name, check_key, extra, reported_at)
VALUES (sqlc.arg(host_id), sqlc.arg(org_id), sqlc.arg(cluster_id), sqlc.arg(name), sqlc.arg(check_key), sqlc.arg(extra), sqlc.arg(reported_at))
ON CONFLICT (host_id) DO UPDATE
  SET cluster_id = EXCLUDED.cluster_id, name = EXCLUDED.name, check_key = EXCLUDED.check_key,
      extra = EXCLUDED.extra, reported_at = EXCLUDED.reported_at;

-- name: UpsertVirtGuests :exec
-- One row per guest the node reports; a guest another node owned moves here.
-- The link columns are the link pass's and are left as they are.
INSERT INTO virt_guests (cluster_id, guest_id, org_id, node_host_id, type, name, status, should_run, ha_state,
  cpu, cpus, memory_bytes, memory_max_bytes, uptime_seconds, last_backup_at, smbios_uuid, macs, reported_at)
SELECT sqlc.arg(cluster_id)::uuid, g.guest_id, sqlc.arg(org_id)::uuid, sqlc.arg(host_id)::uuid, g.type, g.name, g.status,
  g.should_run, g.ha_state, g.cpu, g.cpus, g.memory_bytes, g.memory_max_bytes, g.uptime_seconds,
  CASE WHEN g.last_backup_unix > 0 THEN to_timestamp(g.last_backup_unix) END,
  g.smbios_uuid, string_to_array(g.macs, ',')::text[], sqlc.arg(reported_at)::timestamptz
FROM jsonb_to_recordset(sqlc.arg(guests)::jsonb)
  AS g(guest_id text, type text, name text, status text, should_run boolean, ha_state text, cpu float8, cpus float8,
    memory_bytes bigint, memory_max_bytes bigint, uptime_seconds bigint, last_backup_unix bigint, smbios_uuid text,
    macs text)
ON CONFLICT (cluster_id, guest_id) DO UPDATE
  SET node_host_id = EXCLUDED.node_host_id, type = EXCLUDED.type, name = EXCLUDED.name, status = EXCLUDED.status,
      should_run = EXCLUDED.should_run, ha_state = EXCLUDED.ha_state, cpu = EXCLUDED.cpu, cpus = EXCLUDED.cpus,
      memory_bytes = EXCLUDED.memory_bytes, memory_max_bytes = EXCLUDED.memory_max_bytes,
      uptime_seconds = EXCLUDED.uptime_seconds, last_backup_at = EXCLUDED.last_backup_at,
      smbios_uuid = EXCLUDED.smbios_uuid, macs = EXCLUDED.macs, reported_at = EXCLUDED.reported_at;

-- name: DeleteVirtGuestsGone :exec
-- The node's guests its inventory no longer lists: migrated away (unless
-- the new node reported first and owns the row already) or deleted.
DELETE FROM virt_guests
WHERE org_id = sqlc.arg(org_id) AND cluster_id = sqlc.arg(cluster_id) AND node_host_id = sqlc.arg(host_id)
  AND NOT (guest_id = ANY (sqlc.arg(keep)::text[]));

-- name: DeleteVirtNodeStorages :exec
DELETE FROM virt_storages WHERE org_id = sqlc.arg(org_id) AND node_host_id = sqlc.arg(host_id);

-- name: InsertVirtStorages :exec
INSERT INTO virt_storages (node_host_id, name, org_id, type, shared, active, used_bytes, total_bytes)
SELECT sqlc.arg(host_id)::uuid, s.name, sqlc.arg(org_id)::uuid, s.type, s.shared, s.active, s.used, s.total
FROM jsonb_to_recordset(sqlc.arg(storages)::jsonb)
  AS s(name text, type text, shared boolean, active boolean, used bigint, total bigint)
ON CONFLICT (node_host_id, name) DO NOTHING;

-- name: CloseEmptyVirtClusterAlerts :execrows
-- Backlog 3.133a fix round 1 (I2): when a cluster is left without nodes
-- (its nodes silent or unassigned and swept, a rename or a standalone
-- node joining a cluster, which change the identity), its open merged
-- alerts close 'stale' with their 'closed' event — the same close a host
-- alert gets when its subject stops reporting (SweepStaleAlerts), heard by
-- routes like a resolve. Runs right before DeleteEmptyVirtClusters, in the
-- same transaction; nothing reports an emptied cluster any more, so no
-- cluster pass would ever close them.
WITH emptied AS (
  SELECT c.id FROM virt_clusters c
  WHERE c.org_id = sqlc.arg(org_id) AND NOT EXISTS (SELECT 1 FROM virt_nodes n WHERE n.cluster_id = c.id)
), closed AS (
  UPDATE alerts a SET closed_at = sqlc.arg(now), closed_reason = 'stale'
  WHERE a.org_id = sqlc.arg(org_id) AND a.closed_at IS NULL AND a.cluster_id IN (SELECT id FROM emptied)
  RETURNING a.id, a.org_id
)
INSERT INTO alert_events (org_id, alert_id, at, kind)
SELECT org_id, id, sqlc.arg(now), 'closed' FROM closed;

-- name: DeleteEmptyVirtClusters :exec
-- A cluster without nodes goes, unless an alert, an alert route or a
-- maintenance window names it (backlog 3.133a fix round 1, I2): then it is
-- kept, its history and the operator's routes and windows with it, and a
-- node reporting the same identity again reattaches to it
-- (UpsertVirtCluster). Explicitly deleting a cluster still cascades
-- (migration 00141).
DELETE FROM virt_clusters c
WHERE c.org_id = sqlc.arg(org_id) AND NOT EXISTS (SELECT 1 FROM virt_nodes n WHERE n.cluster_id = c.id)
  AND NOT EXISTS (SELECT 1 FROM alerts a WHERE a.org_id = c.org_id AND a.cluster_id = c.id)
  AND NOT EXISTS (SELECT 1 FROM alert_routes r WHERE r.org_id = c.org_id AND r.scope_cluster_id = c.id)
  AND NOT EXISTS (SELECT 1 FROM maintenance_windows w WHERE w.org_id = c.org_id AND w.cluster_id = c.id);

-- name: VirtOrgHasGuests :one
SELECT EXISTS (SELECT 1 FROM virt_guests WHERE org_id = sqlc.arg(org_id))::boolean;

-- name: ListVirtLinkGuests :many
SELECT cluster_id, guest_id, type, status, smbios_uuid, macs, link_state, match_host_id
FROM virt_guests WHERE org_id = sqlc.arg(org_id)
ORDER BY cluster_id, guest_id;

-- name: ListVirtLinkHosts :many
-- The organization's hosts that report an identifier a guest can match.
SELECT id, COALESCE(facts ->> 'machine_uuid', '')::text AS machine_uuid, COALESCE(facts ->> 'macs', '')::text AS macs
FROM hosts
WHERE org_id = sqlc.arg(org_id) AND (facts ? 'machine_uuid' OR facts ? 'macs');

-- name: UpdateVirtGuestLinks :exec
UPDATE virt_guests g SET link_state = u.link_state, match_host_id = u.match_host_id
FROM jsonb_to_recordset(sqlc.arg(links)::jsonb)
  AS u(cluster_id uuid, guest_id text, link_state text, match_host_id uuid)
WHERE g.org_id = sqlc.arg(org_id) AND g.cluster_id = u.cluster_id AND g.guest_id = u.guest_id;

-- name: ListVirtHostLinks :many
SELECT host_id, cluster_id, guest_id, missing_since FROM virt_host_links WHERE org_id = sqlc.arg(org_id) ORDER BY host_id;

-- name: DeleteVirtHostLinks :exec
DELETE FROM virt_host_links WHERE org_id = sqlc.arg(org_id);

-- name: InsertVirtHostLinks :exec
INSERT INTO virt_host_links (host_id, org_id, cluster_id, guest_id, missing_since)
SELECT l.host_id, sqlc.arg(org_id)::uuid, l.cluster_id, l.guest_id, l.missing_since
FROM jsonb_to_recordset(sqlc.arg(links)::jsonb) AS l(host_id uuid, cluster_id uuid, guest_id text, missing_since timestamptz)
-- A host or cluster deleted since the pass read them has no row left to
-- remember.
WHERE EXISTS (SELECT 1 FROM hosts h WHERE h.org_id = sqlc.arg(org_id) AND h.id = l.host_id)
  AND EXISTS (SELECT 1 FROM virt_clusters c WHERE c.org_id = sqlc.arg(org_id) AND c.id = l.cluster_id);

-- name: ListVirtClusters :many
-- Clusters with at least one node, and clusters kept without nodes because
-- an alert, route or window names them (backlog 3.133a fix round 1, I2;
-- shown with no nodes reporting). An empty cluster nothing names (its last
-- node's host was just deleted) is hidden until the next inventory or
-- sweep removes it.
SELECT c.id, c.kind, c.name, c.standalone, c.extra, c.updated_at,
  (SELECT count(*) FROM virt_nodes n WHERE n.cluster_id = c.id)::int AS nodes,
  (SELECT count(*) FROM virt_guests g WHERE g.cluster_id = c.id)::int AS guests,
  (SELECT count(*) FROM virt_guests g WHERE g.cluster_id = c.id AND g.status = 'running')::int AS guests_running
FROM virt_clusters c
WHERE c.org_id = sqlc.arg(org_id)
  AND (EXISTS (SELECT 1 FROM virt_nodes n WHERE n.cluster_id = c.id)
       OR EXISTS (SELECT 1 FROM alerts a WHERE a.org_id = c.org_id AND a.cluster_id = c.id)
       OR EXISTS (SELECT 1 FROM alert_routes r WHERE r.org_id = c.org_id AND r.scope_cluster_id = c.id)
       OR EXISTS (SELECT 1 FROM maintenance_windows w WHERE w.org_id = c.org_id AND w.cluster_id = c.id))
ORDER BY lower(c.name), c.id;

-- name: GetVirtCluster :one
SELECT c.id, c.kind, c.name, c.standalone, c.extra, c.updated_at
FROM virt_clusters c
WHERE c.org_id = sqlc.arg(org_id) AND c.id = sqlc.arg(id)
  AND (EXISTS (SELECT 1 FROM virt_nodes n WHERE n.cluster_id = c.id)
       OR EXISTS (SELECT 1 FROM alerts a WHERE a.org_id = c.org_id AND a.cluster_id = c.id)
       OR EXISTS (SELECT 1 FROM alert_routes r WHERE r.org_id = c.org_id AND r.scope_cluster_id = c.id)
       OR EXISTS (SELECT 1 FROM maintenance_windows w WHERE w.org_id = c.org_id AND w.cluster_id = c.id));

-- name: ListVirtClusterNodes :many
SELECT n.host_id, n.name, n.extra, n.reported_at, h.name AS host_name
FROM virt_nodes n JOIN hosts h ON h.id = n.host_id
WHERE n.org_id = sqlc.arg(org_id) AND n.cluster_id = sqlc.arg(cluster_id)
ORDER BY n.name;

-- name: ListVirtClusterGuests :many
SELECT g.guest_id, g.type, g.name, g.status, g.should_run, g.ha_state, g.cpu, g.cpus, g.memory_bytes,
  g.memory_max_bytes, g.uptime_seconds, g.last_backup_at, g.link_state, g.match_host_id, g.reported_at,
  g.node_host_id, n.name AS node_name, mh.name AS match_host_name
FROM virt_guests g
JOIN virt_nodes n ON n.host_id = g.node_host_id
LEFT JOIN hosts mh ON mh.id = g.match_host_id
WHERE g.org_id = sqlc.arg(org_id) AND g.cluster_id = sqlc.arg(cluster_id)
ORDER BY length(g.guest_id), g.guest_id;

-- name: ListVirtNodeGuests :many
SELECT g.guest_id, g.type, g.name, g.status, g.should_run, g.ha_state, g.cpu, g.cpus, g.memory_bytes,
  g.memory_max_bytes, g.uptime_seconds, g.last_backup_at, g.link_state, g.match_host_id, g.reported_at,
  g.node_host_id, n.name AS node_name, mh.name AS match_host_name
FROM virt_guests g
JOIN virt_nodes n ON n.host_id = g.node_host_id
LEFT JOIN hosts mh ON mh.id = g.match_host_id
WHERE g.org_id = sqlc.arg(org_id) AND g.node_host_id = sqlc.arg(host_id)
ORDER BY length(g.guest_id), g.guest_id;

-- name: ListVirtClusterStorages :many
SELECT s.node_host_id, n.name AS node_name, s.name, s.type, s.shared, s.active, s.used_bytes, s.total_bytes
FROM virt_storages s JOIN virt_nodes n ON n.host_id = s.node_host_id
WHERE s.org_id = sqlc.arg(org_id) AND n.cluster_id = sqlc.arg(cluster_id)
ORDER BY s.name, n.name;

-- name: GetVirtNodeByHost :one
SELECT n.host_id, n.name, n.extra, n.reported_at, c.id AS cluster_id, c.kind, c.name AS cluster_name, c.standalone
FROM virt_nodes n JOIN virt_clusters c ON c.id = n.cluster_id
WHERE n.org_id = sqlc.arg(org_id) AND n.host_id = sqlc.arg(host_id);

-- name: ListVirtGuestsMatchingHost :many
-- The guests that matched a host alone (spec "Linking"): the linked one, or
-- the contested ones that leave the host ambiguous.
SELECT g.guest_id, g.type, g.name, g.link_state, g.node_host_id, n.name AS node_name, c.id AS cluster_id,
  c.kind, c.name AS cluster_name
FROM virt_guests g
JOIN virt_nodes n ON n.host_id = g.node_host_id
JOIN virt_clusters c ON c.id = g.cluster_id
WHERE g.org_id = sqlc.arg(org_id) AND g.match_host_id = sqlc.arg(host_id) AND g.link_state IN ('linked', 'contested')
ORDER BY c.name, g.guest_id;

-- name: HostPVEVersion :one
SELECT COALESCE(facts ->> 'pve_version', '')::text FROM hosts WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: ListVirtNodesForSweep :many
-- Every node of every organization, for the sweep (instance-level).
SELECT org_id, host_id, check_key, reported_at FROM virt_nodes ORDER BY org_id, host_id;

-- name: DeleteVirtNode :execrows
DELETE FROM virt_nodes WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id);

-- name: ListVirtOrgsWithLinks :many
-- The organizations with guests or remembered host links, for the sweep's
-- relink (instance-level).
SELECT org_id FROM virt_guests UNION SELECT org_id FROM virt_host_links ORDER BY 1;

-- name: VirtClusterNodeCount :one
-- The cluster's nodes, for an operator's delete (fix round 2, R21); no
-- row when the organization has no such cluster.
SELECT (SELECT count(*) FROM virt_nodes n WHERE n.cluster_id = c.id)::int AS nodes
FROM virt_clusters c WHERE c.org_id = sqlc.arg(org_id) AND c.id = sqlc.arg(id);

-- name: DeleteVirtCluster :execrows
-- An operator's delete of a cluster no node reports into: its alerts,
-- alert routes and maintenance windows go with it (ON DELETE CASCADE,
-- migration 00141).
DELETE FROM virt_clusters c
WHERE c.org_id = sqlc.arg(org_id) AND c.id = sqlc.arg(id)
  AND NOT EXISTS (SELECT 1 FROM virt_nodes n WHERE n.cluster_id = c.id);
