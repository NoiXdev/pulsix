-- +goose Up
-- Cluster alerts and the seeded Proxmox VE rules (backlog 3.133a, spec
-- docs/superpowers/specs/2026-11-27-proxmox-check-design.md "Cluster
-- alerts" and "Default alerts", plan
-- docs/superpowers/plans/2026-11-27-proxmox-alerts-3.133a.md R1, R10, R11,
-- R14).
--
-- 1. An alert's subject is a host, as before, or a virtualization cluster
--    (owner decision 8). alerts.cluster_id names the cluster of an alert
--    the cluster pass manages: a cluster alert (host_id NULL — quorum, HA,
--    Ceph, replication, a shared storage, a guest) or a node's "member
--    offline" alert, which keeps the offline node's host_id. host_id loses
--    its NOT NULL; the CHECKs below put the guarantee back in the shape it
--    now has — every alert has a host or a cluster, and only a tuple alert
--    can be without a host. Every existing row passes both CHECKs (they all
--    have a host), nothing is rewritten, and every column a released
--    version reads keeps its meaning for every row it wrote. An older
--    manager refuses to start on this schema (db.CheckSchemaNotNewer). One
--    still running while the new one migrates does not fail: it reads a
--    cluster alert's missing host as the all-zero id and carries on. Its
--    sweep (no cluster_id filter) closes every open cluster alert stale and
--    the new manager reopens it, so notifications repeat; its evaluator
--    opens per-node alerts from the rules seeded below, without merging;
--    and its reconcile can close a node's member alert or fail that node's
--    evaluation on alerts_one_open_per_subject. So stop every manager
--    instance first (docs/upgrades.md).
--    The cluster foreign key cascades like the host one: an explicitly
--    deleted cluster takes its alerts with it. A cluster that merely loses
--    its last node is kept while an alert, a route or a window names it
--    (internal/virt, DeleteEmptyVirtClusters; fix round 1, I2).
--    Adding the two CHECKs scans alerts and the two partial indexes are
--    built under a lock on it; alerts have no retention, so the first start
--    after the upgrade takes longer on a long alert history.
--    unreported_since is when the cluster pass last found nobody reporting
--    a merged subject; the alert closes stale once that has lasted 10
--    minutes (a migrating guest's report moves between nodes in between).
ALTER TABLE alerts ADD COLUMN cluster_id uuid;
ALTER TABLE alerts ADD COLUMN unreported_since timestamptz;
ALTER TABLE alerts ADD CONSTRAINT alerts_cluster_fkey
  FOREIGN KEY (org_id, cluster_id) REFERENCES virt_clusters (org_id, id) ON DELETE CASCADE;
ALTER TABLE alerts ALTER COLUMN host_id DROP NOT NULL;
ALTER TABLE alerts ADD CONSTRAINT alerts_host_or_cluster CHECK (host_id IS NOT NULL OR cluster_id IS NOT NULL);
ALTER TABLE alerts ADD CONSTRAINT alerts_hostless_is_tuple CHECK (host_id IS NOT NULL OR scope = 'tuple');
-- alerts_one_open_per_subject (00049) keeps holding every alert with a
-- host; NULLs are distinct in a unique index, so a cluster alert needs its
-- own.
CREATE UNIQUE INDEX alerts_one_open_per_cluster_subject
  ON alerts (cluster_id, check_key, item, metric) WHERE closed_at IS NULL AND host_id IS NULL;
-- Every alert of a cluster, open or closed: the cluster pass's open
-- alerts, the cluster filter of the list, and whether an empty cluster is
-- kept because its history names it (internal/virt, DeleteEmptyVirtClusters).
CREATE INDEX alerts_cluster_idx ON alerts (cluster_id) WHERE cluster_id IS NOT NULL;

-- 2. Alert routes select clusters: 'clusters' (every cluster of the
--    organization, no target) and 'cluster' (one). The scope CHECK is
--    widened (no row changes) and the target CHECK re-stated with the new
--    column; every existing row satisfies both.
ALTER TABLE alert_routes ADD COLUMN scope_cluster_id uuid;
ALTER TABLE alert_routes ADD CONSTRAINT alert_routes_scope_cluster_fkey
  FOREIGN KEY (org_id, scope_cluster_id) REFERENCES virt_clusters (org_id, id) ON DELETE CASCADE;
ALTER TABLE alert_routes
  DROP CONSTRAINT alert_routes_scope_check,
  ADD CONSTRAINT alert_routes_scope_check
    CHECK (scope IN ('org', 'monitoring_group', 'host', 'clusters', 'cluster'));
ALTER TABLE alert_routes
  DROP CONSTRAINT alert_routes_scope_target,
  ADD CONSTRAINT alert_routes_scope_target CHECK (
    (scope = 'org'              AND scope_group_id IS NULL     AND scope_host_id IS NULL     AND scope_cluster_id IS NULL) OR
    (scope = 'monitoring_group' AND scope_group_id IS NOT NULL AND scope_host_id IS NULL     AND scope_cluster_id IS NULL) OR
    (scope = 'host'             AND scope_group_id IS NULL     AND scope_host_id IS NOT NULL AND scope_cluster_id IS NULL) OR
    (scope = 'clusters'         AND scope_group_id IS NULL     AND scope_host_id IS NULL     AND scope_cluster_id IS NULL) OR
    (scope = 'cluster'          AND scope_group_id IS NULL     AND scope_host_id IS NULL     AND scope_cluster_id IS NOT NULL)
  );

-- 3. A maintenance window can cover a cluster: its alerts, its nodes'
--    alerts and its guests' (internal/alerts' window lookup). Ansible runs
--    are not guarded by it (maintenance.HostsInMaintenance leaves the kind
--    out, as it does monitoring groups).
ALTER TABLE maintenance_windows ADD COLUMN cluster_id uuid;
ALTER TABLE maintenance_windows ADD CONSTRAINT maintenance_windows_cluster_fkey
  FOREIGN KEY (org_id, cluster_id) REFERENCES virt_clusters (org_id, id) ON DELETE CASCADE;
ALTER TABLE maintenance_windows
  DROP CONSTRAINT maintenance_windows_target_kind_check,
  ADD CONSTRAINT maintenance_windows_target_kind_check
    CHECK (target_kind IN ('host', 'inventory_group', 'monitoring_group', 'org', 'cluster'));
ALTER TABLE maintenance_windows ADD CONSTRAINT maintenance_windows_cluster_kind_check
  CHECK ((target_kind = 'cluster') = (cluster_id IS NOT NULL));

-- 4. Eleven starter rules join internal/rules.SeedRules() (spec "Default
--    alerts"). They match nothing in an organization without a proxmox
--    check. This backfills them for every organization that already
--    exists, the way 00135 did: plain SQL, so the values below — the ast
--    jsonb is what Form.Compile (or, for the one expression rule, Parse)
--    builds, the source what Format renders — must stay in sync with
--    SeedRules() by hand. TestRulesBackfillMatchesSeedRules runs the
--    statement between the markers and compares it with SeedRules();
--    TestProxmoxRulesMigrationMatchesSeedForOrg compares the migrated rows
--    with SeedForOrg's, column for column. An organization that already
--    holds a rule of one of the names keeps it and gets no second one.
--    Upgrading turns a currently bad Proxmox state into an alert on the
--    first evaluation after the migration (docs/upgrades.md).
-- rules-seed-backfill:begin
INSERT INTO check_rules (
  id, org_id, name, enabled, origin, scope, check_key, metric, severity,
  mode, ast, clear_ast, source, for_duration
)
SELECT gen_random_uuid(), o.id, v.name, true, 'seed', 'org', 'proxmox', v.metric, v.severity,
  v.mode, v.ast::jsonb, v.clear_ast::jsonb, v.source, '0'::interval
FROM organizations o
CROSS JOIN (VALUES
  (
    'Proxmox cluster not quorate', 'pve.quorate', 'crit', 'form',
    '{"kind":"compare","op":"<","args":[{"kind":"metric","name":"pve.quorate"},{"kind":"number","num":1}]}',
    NULL, 'pve.quorate < 1'
  ),
  (
    'Proxmox node offline', 'pve.online', 'crit', 'form',
    '{"kind":"compare","op":"<","args":[{"kind":"metric","name":"pve.online"},{"kind":"number","num":1}]}',
    NULL, 'pve.online < 1'
  ),
  (
    'Proxmox storage not active', 'pve.active', 'crit', 'form',
    '{"kind":"compare","op":"<","args":[{"kind":"metric","name":"pve.active"},{"kind":"number","num":1}]}',
    NULL, 'pve.active < 1'
  ),
  (
    'Proxmox storage usage warning', 'pve.used_pct', 'warn', 'form',
    '{"kind":"compare","op":">=","args":[{"kind":"metric","name":"pve.used_pct"},{"kind":"number","num":85}]}',
    '{"kind":"compare","op":"<","args":[{"kind":"metric","name":"pve.used_pct"},{"kind":"number","num":80}]}',
    'pve.used_pct >= 85'
  ),
  (
    'Proxmox storage usage critical', 'pve.used_pct', 'crit', 'form',
    '{"kind":"compare","op":">=","args":[{"kind":"metric","name":"pve.used_pct"},{"kind":"number","num":95}]}',
    '{"kind":"compare","op":"<","args":[{"kind":"metric","name":"pve.used_pct"},{"kind":"number","num":90}]}',
    'pve.used_pct >= 95'
  ),
  (
    'Proxmox guest not running', 'pve.status', 'crit', 'expression',
    '{"kind":"and","args":[{"kind":"label","name":"pve.status","op":"!=","str":"running"},{"kind":"compare","op":"==","args":[{"kind":"metric","name":"pve.should_run"},{"kind":"number","num":1}]}]}',
    NULL, 'pve.status != "running" and pve.should_run == 1'
  ),
  (
    'Proxmox backup too old', 'pve.backup_age_seconds', 'warn', 'form',
    '{"kind":"compare","op":">","args":[{"kind":"metric","name":"pve.backup_age_seconds"},{"kind":"number","num":172800}]}',
    NULL, 'pve.backup_age_seconds > 172800'
  ),
  (
    'Proxmox HA error', 'pve.ha_errors', 'crit', 'form',
    '{"kind":"compare","op":">","args":[{"kind":"metric","name":"pve.ha_errors"},{"kind":"number"}]}',
    NULL, 'pve.ha_errors > 0'
  ),
  (
    'Ceph health warning', 'pve.ceph_health', 'warn', 'form',
    '{"kind":"label","name":"pve.ceph_health","op":"in","values":["HEALTH_WARN"]}',
    NULL, 'pve.ceph_health in ("HEALTH_WARN")'
  ),
  (
    'Ceph health error', 'pve.ceph_health', 'crit', 'form',
    '{"kind":"label","name":"pve.ceph_health","op":"in","values":["HEALTH_ERR"]}',
    NULL, 'pve.ceph_health in ("HEALTH_ERR")'
  ),
  (
    'Proxmox replication failed', 'pve.replication_fail_count', 'crit', 'form',
    '{"kind":"compare","op":">","args":[{"kind":"metric","name":"pve.replication_fail_count"},{"kind":"number"}]}',
    NULL, 'pve.replication_fail_count > 0'
  )
) AS v(name, metric, severity, mode, ast, clear_ast, source)
WHERE NOT EXISTS (SELECT 1 FROM check_rules r WHERE r.org_id = o.id AND r.name = v.name);
-- rules-seed-backfill:end

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
-- Only the seed rows of the eleven names; an operator's rule of any name
-- stays. Cluster alerts, routes and windows go first: the restored
-- constraints have no place for them.
DELETE FROM check_rules
WHERE origin = 'seed' AND name IN (
  'Proxmox cluster not quorate', 'Proxmox node offline', 'Proxmox storage not active',
  'Proxmox storage usage warning', 'Proxmox storage usage critical', 'Proxmox guest not running',
  'Proxmox backup too old', 'Proxmox HA error', 'Ceph health warning', 'Ceph health error',
  'Proxmox replication failed'
);
DELETE FROM maintenance_windows WHERE target_kind = 'cluster';
ALTER TABLE maintenance_windows DROP CONSTRAINT maintenance_windows_cluster_kind_check;
ALTER TABLE maintenance_windows
  DROP CONSTRAINT maintenance_windows_target_kind_check,
  ADD CONSTRAINT maintenance_windows_target_kind_check
    CHECK (target_kind IN ('host', 'inventory_group', 'monitoring_group', 'org'));
ALTER TABLE maintenance_windows DROP COLUMN cluster_id;
DELETE FROM alert_routes WHERE scope IN ('clusters', 'cluster');
ALTER TABLE alert_routes
  DROP CONSTRAINT alert_routes_scope_target,
  ADD CONSTRAINT alert_routes_scope_target CHECK (
    (scope = 'org'              AND scope_group_id IS NULL     AND scope_host_id IS NULL) OR
    (scope = 'monitoring_group' AND scope_group_id IS NOT NULL AND scope_host_id IS NULL) OR
    (scope = 'host'             AND scope_group_id IS NULL     AND scope_host_id IS NOT NULL)
  );
ALTER TABLE alert_routes
  DROP CONSTRAINT alert_routes_scope_check,
  ADD CONSTRAINT alert_routes_scope_check CHECK (scope IN ('org', 'monitoring_group', 'host'));
ALTER TABLE alert_routes DROP COLUMN scope_cluster_id;
DELETE FROM alerts WHERE host_id IS NULL;
DROP INDEX alerts_cluster_idx;
DROP INDEX alerts_one_open_per_cluster_subject;
ALTER TABLE alerts DROP CONSTRAINT alerts_hostless_is_tuple;
ALTER TABLE alerts DROP CONSTRAINT alerts_host_or_cluster;
ALTER TABLE alerts ALTER COLUMN host_id SET NOT NULL;
ALTER TABLE alerts DROP COLUMN unreported_since;
ALTER TABLE alerts DROP COLUMN cluster_id;
