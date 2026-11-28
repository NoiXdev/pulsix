-- The cluster pass (backlog 3.133a, plan
-- docs/superpowers/plans/2026-11-27-proxmox-alerts-3.133a.md R2-R9):
-- internal/alerts' cluster.go merges what every node of a virtualization
-- cluster reports into one alert per cluster subject. Every statement
-- below runs on the evaluator's own per-host transaction, unscoped like
-- the rest of the lifecycle (alerts.sql's header), so each names org_id.

-- name: GetAlertNodeContext :one
-- The evaluated host as a cluster node: its cluster and the check key its
-- inventory arrives under. No row: the host is not a node (yet).
SELECT cluster_id, check_key FROM virt_nodes
WHERE org_id = @org_id AND host_id = @host_id;

-- name: ListAlertNodeStorages :many
-- The storages the node's inventory lists, and whether each is shared —
-- what decides whether a storage tuple is the node's or the cluster's.
SELECT name, shared FROM virt_storages
WHERE org_id = @org_id AND node_host_id = @host_id;

-- name: LockClusterAlerts :exec
-- Serialises the cluster pass of one cluster across every node's
-- evaluation (R4). Its key space ('virt-alerts:') is its own, apart from
-- the inventory's per-organization lock ('virt:').
SELECT pg_advisory_xact_lock(hashtextextended('virt-alerts:' || sqlc.arg(cluster_id)::uuid::text, 0));

-- name: ListClusterNodeHosts :many
-- The cluster's nodes by name: a member/<name> tuple's alert belongs to
-- the host of node <name> (R2).
SELECT host_id, name FROM virt_nodes
WHERE org_id = @org_id AND cluster_id = @cluster_id;

-- name: ListClusterReporterStates :many
-- Every node's current state of the given (item, metric) pairs: the
-- reporters of the subjects one pass decides (R7). A node's state counts
-- only under the check key its inventory arrives under. shared is the
-- reporting node's own view of a storage item's storage (false for every
-- other item). keys are item || U+001F || metric (sqlc cannot type a
-- two-array unnest; no item or metric carries a control character).
-- items repeats the keys' items so the primary key's (host_id, check_key,
-- item) prefix bounds the scan to the subjects asked for, instead of every
-- proxmox row of every node (fix round 1, M6).
SELECT s.host_id, n.name AS node, s.item, s.metric, s.state, s.since, s.flapping,
       s.last_value, s.last_label, s.evaluated_at, s.unmeasured_at,
       COALESCE(st.shared, false)::boolean AS shared
FROM check_states s
JOIN virt_nodes n ON n.org_id = s.org_id AND n.host_id = s.host_id AND n.check_key = s.check_key
LEFT JOIN virt_storages st ON st.org_id = s.org_id AND st.node_host_id = s.host_id AND s.item = 'storage/' || st.name
WHERE n.org_id = @org_id AND n.cluster_id = @cluster_id AND s.vantage = ''
  AND s.item = ANY(@items::text[])
  AND (s.item || E'\x1f' || s.metric) = ANY(@keys::text[])
ORDER BY n.name, s.item, s.metric;

-- name: ListOpenClusterAlerts :many
-- The open alerts the cluster pass manages for one cluster: its cluster
-- alerts and its nodes' member alerts.
SELECT * FROM alerts
WHERE org_id = @org_id AND cluster_id = @cluster_id::uuid AND closed_at IS NULL
ORDER BY host_id NULLS FIRST, check_key, item, metric;

-- name: InsertMergedAlert :one
-- ActionOpen for a merged subject: a cluster alert (host_id NULL) or a
-- member alert (the offline node's host). was_flapping starts as any
-- reporter's flapping flag, as a host alert's starts from its own
-- check_states row (fix round 1, N1).
INSERT INTO alerts (
  org_id, host_id, cluster_id, scope, check_key, item, metric,
  opened_at, severity, peak_severity, severity_changed_at, detail, was_flapping
) VALUES (
  @org_id, sqlc.narg(host_id), @cluster_id::uuid, 'tuple', @check_key, @item, @metric,
  @opened_at, @severity, @severity, @opened_at, sqlc.narg(detail), @was_flapping
)
RETURNING id;

-- name: SetAlertUnreported :execrows
-- R6: when the pass first found nobody reporting the subject, or NULL
-- once somebody does again.
UPDATE alerts SET unreported_since = sqlc.narg(since)
WHERE org_id = @org_id AND id = @id AND closed_at IS NULL;

-- name: ListOpenHostlessAlerts :many
-- The organization's open cluster alerts without a host, each with the
-- host its windows are looked up by: a guest's current node, or a
-- standalone cluster's node, or none (the all-zero id). The alert list's
-- muted filter then asks once per distinct (host, cluster) rather than once
-- per alert (fix round 1, M7).
SELECT a.*, COALESCE(
    (SELECT g.node_host_id FROM virt_guests g
     WHERE g.org_id = a.org_id AND g.cluster_id = a.cluster_id
       AND (a.item LIKE 'qemu/%' OR a.item LIKE 'lxc/%') AND g.guest_id = split_part(a.item, '/', 2)),
    (SELECT n.host_id FROM virt_nodes n JOIN virt_clusters c ON c.id = n.cluster_id
     WHERE n.org_id = a.org_id AND n.cluster_id = a.cluster_id AND c.standalone LIMIT 1),
    '00000000-0000-0000-0000-000000000000')::uuid AS mute_host_id
FROM alerts a
WHERE a.org_id = @org_id AND a.host_id IS NULL AND a.closed_at IS NULL;
