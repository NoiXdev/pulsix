# Proxmox VE monitoring, part 2: cluster alerts and default rules (backlog 3.133a) — implementation plan

> **For agentic workers:** steps use checkbox (`- [ ]`) syntax.

**Goal:** an alert's subject is a host, as today, or a virtualization cluster (owner decision 8). The Proxmox tuples that describe the cluster (quorum, HA, Ceph, replication, shared storage usage, guests) raise one alert per cluster however many nodes report them, "member node offline" lands on the offline node's own host, routes and maintenance windows can select clusters, and eleven seeded rules (with a backfill for existing organizations) cover the spec's "Default alerts".

**Architecture:** rules keep evaluating per host, unchanged: every node judges its own `pve.*` tuples with the ordinary (seeded, editable) rules. The merge happens in the alert lifecycle. `alerts.Service.Apply` splits the host's evaluation: tuples that belong to the cluster leave the host's own `Reconcile`, and a second pure function, `ReconcileCluster`, decides the cluster's merged subjects from every node's committed `check_states`, inside the evaluating node's transaction under a per-cluster advisory lock. Merged alerts carry `alerts.cluster_id`; a pure cluster alert has no host. Routes, maintenance windows, the follower, escalation, the API and the SPA learn the cluster subject.

**Spec:** `docs/superpowers/specs/2026-11-27-proxmox-check-design.md` ("Default alerts", "Cluster alerts", owner decision 8), backlog row 3.133a (with part 1's notes N9), part 1's plan `2026-11-27-proxmox-part1-3.133.md`.

## Global Constraints
- Layers per `CLAUDE.md`; package tests only (`go test -race -timeout 900s ./internal/<pkg>/...`, `internal/api` with `-timeout 1800s -run …`); never `go test ./...`, `make test` or `internal/e2e`. Run `internal/backup`, `internal/db`, `internal/rules`, `internal/alerts`, `internal/alertroutes`, `internal/maintenance`, `internal/virt` after the migration.
- `golangci-lint run` on touched packages and `gofmt -s -l` clean before every commit; SPA `npx vitest run <files>`, `npm run lint`, `npx tsc -b`.
- Generated code only through `make sqlc` (sqlc from `~/go/bin`) and `npm run api:gen`.
- Migration additive under `docs/upgrades.md` (R1 argues the one relaxed NOT NULL); no agent or proto change.
- Store tests compare timestamps truncated to microseconds.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 Schema: `alerts.host_id` becomes nullable, replaced by a CHECK (owner to confirm).** Migration 00141 adds `alerts.cluster_id` (→ `virt_clusters (org_id, id)` ON DELETE CASCADE, like a host's alerts going with the host) and `alerts.unreported_since`, drops `host_id`'s NOT NULL and adds `CHECK (host_id IS NOT NULL OR cluster_id IS NOT NULL)` and `CHECK (host_id IS NOT NULL OR scope = 'tuple')`, plus the partial unique index `alerts_one_open_per_cluster_subject (cluster_id, check_key, item, metric) WHERE closed_at IS NULL AND host_id IS NULL` (the existing index keeps serving every row with a host). Why not another shape: `docs/upgrades.md`'s additive rule exists so that nothing a shipped release reads disappears; every column and every existing row stay as they are, the CHECKs validate all existing rows, and an older manager never runs against this schema (`CheckSchemaNotNewer` refuses at start, a downgrade is a restore). The only exposure is an older manager still running while the new one migrates, which the usual "stop every manager instance first" note covers (as for 00087, 00092). The alternatives cost far more and fail the owner's decision: a parallel `cluster_alerts` table would duplicate the lifecycle, events, ledger, escalation and ack/snooze that all reference `alerts(id)`; a hidden host per cluster would leak into every host list; a node "anchor" host is the pinning the owner rejected. — Cost if wrong: an operator who rolls managers without stopping the old one sees its alert list fail while a cluster alert is open.
- **R2 Which tuples merge.** A tuple of a `pve.*` metric (the catalogue ties `pve.` to the proxmox plugin) belongs to the cluster when its item is `cluster`, `replication/<job>`, `qemu/<vmid>`, `lxc/<vmid>`, `member/<node>`, or `storage/<id>` for a storage the reporting node marks shared, except `pve.active` (a storage not active belongs to the node, spec). Everything else (`node`, a local storage, `pve.active`) stays the host's own, exactly as today. The merged subject's check key is the plugin key `proxmox` (nodes may use different instance keys). `member/<X>` merges onto the host of node X in the same cluster (spec: the offline node itself, so its own windows mute it), carrying the cluster too; a member without a Pulsix node becomes a cluster subject. — Cost if wrong: a storage switched between local and shared moves its alert once (closed stale, opened on the other subject).
- **R3 Waiting for the inventory.** A merged-kind tuple on a host that is not yet a node (first round, before the inventory lands) and a storage the node's inventory does not list yet raise no alert until the inventory is in: no per-host alert that would close and reopen as a cluster alert a minute later. A storage beyond the inventory's cap of 256 never alerts (documented).
- **R4 Evaluation stays per host; the merge is the lifecycle's.** Seeded rules are ordinary org-scope rules, editable, with hysteresis and `for` per node. `Apply` hands the host's `Reconcile` only its own tuples; merged tuples join the host's `Unmeasured` for that call, so a per-host alert left on one (an operator's rule from before, a storage that became shared) closes `stale`. Then, if the host is a node, it takes `pg_advisory_xact_lock(hashtextextended('virt-alerts:'||cluster_id, 0))` and runs `ReconcileCluster`. READ COMMITTED: after the lock, every other node's last committed states are visible and this host's own uncommitted ones are, so the last node to commit decides on the full picture. — Cost if wrong: node evaluations of one cluster serialise for the few milliseconds of the merged pass.
- **R5 The merged verdict** (`ReconcileCluster`, pure, table-tested): per subject, over its reporters (node states of that item and metric; a state that is unknown or unmeasured since its judgement is not a reporter's verdict — the node's own host alert covers a dead node, spec): any warn/crit → open or move to the worst, opened at the earliest `since` among the worst; none warn/crit and at least one ok → close `resolved` (or latch `was_flapping` while any reporter flaps, as `closeOrFlap`); only unknown reporters → nothing changes. "Any node reports it" is the spec's split-brain call.
- **R6 A subject nobody reports** (a guest between its old node's forget and its new node's first report, a deleted guest, a member that left): the alert's `unreported_since` is set on the first pass that finds no reporter row, cleared when one returns, and the alert closes `stale` once `unreportedGrace` = 10 min have passed. A migration therefore never ends a guest alert (spec), a vanished subject ends within minutes. Adoption (backlog 4.39) is not applied to merged subjects: they close stale only through this grace.
- **R7 Which subjects a pass looks at:** the open merged alerts of the cluster, plus the subjects of this host's merged tuples that read warn or crit. Their reporters are read from every node of the cluster. A subject that is ok everywhere and has no alert needs nothing, and a subject another node finds bad is that node's evaluation to open. Bounded by what is wrong, not by the guest count.
- **R8 "Shows which nodes reported what."** The detail text written at an opening and at each severity change lists the reporters, worst first: `pve1: crit (0) · pve2: ok (1) · pve3: unknown` (value or label, cut to 512 bytes). The alert detail route adds a live `reporters` list (node, host, state, value or label, since) read from `check_states` for a merged alert.
- **R9 Sweep and forget leave merged alerts alone.** `SweepStaleAlerts`, `CloseForgottenAlerts` and `CloseForgottenMetricAlerts` add `cluster_id IS NULL`; `ListOpenAlertsForHost` and `ListRecentlyClosedAlertsForHost` too, so a member alert on host X is never touched by X's own reconcile. Merged alerts close through R5/R6 only, or go with their cluster (R1 cascade; a cluster is deleted once no node is left, part 1 R10/R24).
- **R10 Routes.** Two scopes join `org`, `monitoring_group`, `host`: `clusters` (every cluster, no target) and `cluster` (one, `scope_cluster_id` → `virt_clusters` ON DELETE CASCADE, the way a host route dies with its host). An `org` route is the organization's catch-all (`scopeCovers` returns true for it unconditionally) and also catches cluster alerts: no default route is seeded, so excluding them would leave every organization whose routing is a catch-all route — the default shape — without cluster alerts. Host and monitoring-group routes match exactly what they match today and never a host-less cluster alert. A member alert (R2) is the offline node's host alert and its cluster's: host, group, org, `clusters` and its `cluster` routes all match it. — Cost if wrong: an operator with only host routes must add a cluster route to hear cluster alerts; the alert list shows them either way.
- **R11 Maintenance windows.** Target kind `cluster` (`maintenance_windows.cluster_id` → `virt_clusters` ON DELETE CASCADE). One lookup serves every alert: windows of the organization, of the effective host (the alert's host, or for a guest alert the guest's current node from `virt_guests`) and its inventory groups, and of the alert's cluster and the effective host's cluster. So a cluster window mutes the cluster's alerts and its nodes' own alerts, and a guest alert is also muted by a window on the node it runs on now (spec). Ansible runs are not guarded by a cluster window (`HostsInMaintenance` leaves the kind out, as it does monitoring groups): the cluster is a monitoring notion; a run is guarded by host or inventory-group windows. `WindowsForHost`/`LatestCoverageEnd` take an `alerts.MuteTarget{HostID, ClusterID, GuestItem}` instead of a host id.
- **R12 Notifications.** A cluster alert's item names the cluster as its subject (`host_name` carries the cluster's name), `notify.AlertItem` gains `cluster_id` (omitted when empty) and keeps `host_id` as the all-zero id on a cluster alert rather than becoming optional — no webhook consumer loses a field it reads today — and its link is `/clusters/<id>`. The follower's two reads `LEFT JOIN` hosts and clusters instead of an inner join that would drop every cluster alert silently. — Cost if wrong: a consumer that looks hosts up by `host_id` finds none for a cluster alert.
- **R13 API.** `AlertDTO.host_id`/`host_name` stay required and are `""` on a cluster alert (same reasoning as R12: no client loses a field), `cluster_id`/`cluster_name` are added (omitted when empty); the list takes `?cluster=` (the cluster's alerts, member alerts included); the detail adds `reporters`. Route and window DTOs take the new scope/target kinds with `scope_id`/`target_id` naming the cluster. Read access stays `checks.read` (alerts are org-level reads today). The host page's route view (`ForHost`) still shows the routes covering the host's own alerts; cluster routes do not appear there.
- **R14 Seeded rules** (eleven, org scope; names below; storage hysteresis as the spec): `Proxmox cluster not quorate` (`pve.quorate < 1`, crit), `Proxmox node offline` (`pve.online < 1`, crit), `Proxmox storage not active` (`pve.active < 1`, crit), `Proxmox storage usage warning` (`pve.used_pct >= 85`, clear `< 80`, warn), `Proxmox storage usage critical` (`>= 95`, clear `< 90`, crit), `Proxmox guest not running` (expression `pve.status != "running" and pve.should_run == 1` on `pve.status`, crit — the first seeded expression rule; the form editor cannot hold two metrics), `Proxmox backup too old` (`pve.backup_age_seconds > 172800`, warn; a guest without a backup reports no age and raises nothing, spec), `Proxmox HA error` (`pve.ha_errors > 0`, crit; counts `hastate == error` only, N9), `Ceph health warning` (`pve.ceph_health in ("HEALTH_WARN")`, warn), `Ceph health error` (`in ("HEALTH_ERR")`, crit), `Proxmox replication failed` (`pve.replication_fail_count > 0`, crit). No rule on `pve.updates_pending` or `pve.version` (spec; N9: the version is missing in the first round). Backfill in 00141 between the `rules-seed-backfill` markers, skipping a name the organization already has.
- **R16 A storage's reporters** are the nodes that mark it shared (a node that sees the same storage id as local is not one); an alert detail lists only those.
- **R17 Commits.** Tasks 1 and 2 landed in one commit (the backfill test needs both), tasks 3–5 in one (the mute-target signature crosses `alerts` and `alertroutes`).
- **R15 Version skew.** No agent or wire change. Stop every manager before the upgrade (R1). Upgrading turns a currently bad Proxmox state into alerts on the first evaluation (docs/upgrades.md).

## Review Focus
- A cluster-wide condition alerts once, not once per node: `TestReconcileClusterOpensOnceForManyReporters`, `TestApplyMergesClusterTuplesAcrossNodes` (store).
- A migration never ends a guest alert; a vanished subject ends after the grace: `TestReconcileClusterKeepsUnreportedWithinGrace`, `TestReconcileClusterClosesUnreportedAfterGrace`, `TestApplyGuestAlertSurvivesMigration`.
- Member offline lands on the offline node's host: `TestClusterSubjectMemberOnNodeHost`.
- Existing routes match what they matched: `TestScopeCoversCluster` (table: org yes, clusters yes, cluster C yes / D no, host and group no for a cluster alert, all as before for host alerts).
- A guest alert muted by its node's window: `TestWindowsForGuestFollowsItsNode` (store).
- The follower delivers a cluster alert: `TestUndecidedEventsIncludeClusterAlerts`.
- Seed and backfill agree: `TestRulesBackfillMatchesSeedRules` (extended), `TestProxmoxRulesMigrationMatchesSeedForOrg`.

## Task 1: Migration 00141 and the schema
- `internal/db/migrations/00141_cluster_alerts.sql` (R1, R10, R11, R14 backfill); `make sqlc`; mechanical fallout of the nullable `host_id` in `internal/alerts`/`internal/alertroutes`; backup fixture rows (a cluster alert, a cluster route, a cluster window).
- Tests: `TestClusterAlertSchema` (alerts), backup round trip, db migration tests.
- [ ] Commit `feat(db): cluster alert subjects, cluster routes and windows`.

## Task 2: Seeded rules (`internal/rules`)
- `seed.go` eleven rows; migration tests for the backfill.
- Tests: `TestSeedRulesCompile` (existing), `TestRulesBackfillMatchesSeedRules`, `TestProxmoxRulesMigrationMatchesSeedForOrg`.
- [ ] Commit `feat(rules): seeded Proxmox VE rules`.

## Task 3: The merged lifecycle (`internal/alerts`)
- `cluster.go` (classification R2/R3, `ReconcileCluster` R5–R8, detail text), `store_sql_cluster.go` (node context, lock, reporters, open merged, insert, unreported), `Service.Apply` split (R4).
- Tests: `TestClassifyTuple`, `TestReconcileCluster*`, `TestApplySplitsMergedTuples` (fake), store `TestApplyMergesClusterTuplesAcrossNodes`, `TestApplyGuestAlertSurvivesMigration`, `TestSweepLeavesClusterAlerts`.
- [ ] Commit `feat(alerts): one alert per cluster for what every node reports`.

## Task 4: Reads and mutes (`internal/alerts`)
- `MuteTarget`, `WindowsFor`, `LatestCoverageEnd` by target (R11); list/get with cluster name and `ClusterID` filter; reporters on the detail; muted filter for host-less alerts.
- Tests: `TestWindowsForGuestFollowsItsNode`, `TestWindowsForHostIncludesItsClusterWindow`, `TestListFiltersByCluster`, `TestGetClusterAlertReporters`.
- [ ] Commit `feat(alerts): cluster alerts in the list, the detail and the mute`.

## Task 5: Routes, follower, escalation (`internal/alertroutes`, `internal/notify`)
- Scopes `clusters`/`cluster` (R10); follower reads with LEFT JOINs and cluster fields; `AlertItem` optional host, `cluster_id`, URL (R12); escalation by mute target.
- Tests: `TestScopeCoversCluster`, `TestValidateClusterScopes`, store `TestRouteClusterScopeRoundTrip`, `TestUndecidedEventsIncludeClusterAlerts`.
- [ ] Commit `feat(alertroutes): routes select clusters and deliver cluster alerts`.

## Task 6: Maintenance (`internal/maintenance`)
- Target kind `cluster`, validation, store columns; `HostsInMaintenance` leaves it out (R11).
- Tests: `TestValidateClusterTarget`, store round trip, `TestHostsInMaintenanceIgnoresClusterWindows`.
- [ ] Commit `feat(maintenance): a window can cover a cluster`.

## Task 7: API (`internal/api`) and the generated client
- Alert DTO and list filter (R13), route and window DTOs; `npm run api:gen`.
- Tests: `TestAlertRoutesClusterAlert`, route and window handler cases.
- [ ] Commit `feat(api): cluster alerts, cluster routes and cluster windows`.

## Task 8: SPA
- Alert list and detail show the cluster (link to `/clusters/<id>`) and the reporters; the cluster page gets an alerts panel; route editor scopes; window editor target.
- Tests: `AlertRow.test.tsx`, `ClusterPage.test.tsx`, route and window editor tests.
- [ ] Commit `feat(web): cluster alerts, routes and windows`.

## Task 9: Docs
- Backlog 3.133a → done; `docs/upgrades.md` (00141).
- [ ] Commit `docs: backlog 3.133a done`.
