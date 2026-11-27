# Proxmox VE monitoring, part 1 (backlog 3.133) — implementation plan

> **For agentic workers:** steps use checkbox (`- [ ]`) syntax.

**Goal:** a `proxmox` agent check reports each Proxmox VE node's own state, its guests, the storages it sees and the cluster-wide state as ordinary check observations, and the cluster inventory as its own additive agent message; the manager keeps a generic virtualization-cluster model (clusters, nodes, guests, storages), moves a migrated guest at once, links a guest to its own Pulsix host, and the GUI shows clusters, the node's guests and the guest's node. Part 2 (cluster alerts and the seeded default rules) is a separate backlog row.

**Architecture:** agent: `internal/agent/checks/plugins/proxmox` (a `Source` interface over `pvesh … --output-format json` and the few `/etc/pve` files, a thin exec adapter, everything else pure over JSON) implements a new optional `checks.InventoryPlugin`; the scheduler hands its `checks.Inventory` to an inventory sink next to the results sink; the loop redacts it, sends it as `AgentMessage.virtualization_inventory` when connected and keeps only the latest per check key while disconnected. New facts `pve_version`, `machine_uuid`, `macs`. Manager: `internal/virt` (service, store on sqlc, pure linking and migration logic), fed by `agentapi` (inventory, and a relink after facts); migration 00140 adds `virt_clusters`, `virt_nodes`, `virt_guests`, `virt_storages`; three read routes; SPA cluster list and view, a Proxmox section on the host overview.

**Spec:** `docs/superpowers/specs/2026-11-27-proxmox-check-design.md` (owner approved 2026-11-27; binding). Part 1 = "Reading Proxmox on the node", "Guests that should run" (facts only), "Migration", "Linking", "Turning it on", "GUI", "Data and wire". Not here: "Cluster alerts", "Default alerts".

## Global Constraints
- Layers per `CLAUDE.md`; package tests only (`go test -race -timeout 900s ./internal/<pkg>/...`, `internal/api` with `-timeout 1800s`, filtered while working and once whole after adding the plugin); never `go test ./...`, `make test` or `internal/e2e`. Run `internal/backup` and `internal/db` after the migration.
- `golangci-lint run` on touched packages, `gofmt -s -l` clean before every commit; SPA `npx vitest run <files>`, `npm run lint`, `npx tsc -b`.
- Generated code only through `make buf-generate`, `make sqlc`, `npm run api:gen` (tools from the scratchpad).
- Migration additive; proto additive both ways. Tests never contact a Proxmox host: fixtures only.
- Conventional Commits, footer `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Rulings
- **R1 No node to spike on.** Task 1 is the spike as a written procedure, **PENDING**, not executed. The pvesh fixtures are derived from the Proxmox VE API schema (api-viewer) and documentation, not recorded, and say so in `testdata/README.md`; the adapter is thin (one `exec` per path, raw JSON out) so recorded fixtures replace them file for file. — Cost if wrong: a field shape differs on a real node; the spike's fixtures fix the parser, not the design.
- **R2 Sources (non-mounting only, spec).** Every tick: `/cluster/status`, `/cluster/resources` (this node's rows), `/nodes/{node}/status`, `/cluster/ha/status/current`, `/nodes/{node}/replication`, and `/cluster/ceph/status` only while `/etc/pve/ceph.conf` exists. Every 15 min (cached between): `/storage`, `/nodes/{node}/subscription`, `/nodes/{node}/apt/update`, and backup listings `/nodes/{node}/storage/{id}/content --content backup` only for storages that need no mount: type `pbs`, or type `dir` that is not `shared` and has no `is_mountpoint`, enabled, `available` on this node. Files: `/etc/pve/pve-root-ca.pem`, and each guest's config `/etc/pve/nodes/<node>/{qemu-server,lxc}/<vmid>.conf` (the pmxcfs file the API itself reads; `onboot`, `smbios1`, `netN` of the main section), cached 15 min and read at once for a new guest — one pvesh process per guest would cost about half a second each. Each pvesh call has its own 20 s deadline and a 4 MiB output cap. — Cost if wrong: the spike shows a call that needs a unit change; the plan then goes back to the owner (spec).
- **R3 Not a Proxmox node** (no `/etc/pve/local` or no `pvesh`): one error observation, item `node`, metric `pve.version`, "not a Proxmox VE node"; no inventory.
- **R4 Templates are not guests** (`template: 1` rows are skipped): they never run and have no agent.
- **R5 Items and metrics.** `node`: `pve.version` (label), `pve.cpu_pct`, `pve.memory_pct`, `pve.load1`, `pve.subscription` (label), `pve.updates_pending`. `cluster`: `pve.quorate` (clustered only), `pve.nodes`, `pve.nodes_online`, `pve.ha_resources`, `pve.ha_errors`, `pve.ceph_health` (label, with Ceph only). `member/<node>`: `pve.online`. `storage/<id>`: `pve.active`, `pve.used_pct`, `pve.used_bytes`, `pve.total_bytes`. `qemu/<vmid>`, `lxc/<vmid>`: `pve.status` (label), `pve.should_run`, `pve.cpu_pct` (of its cores), `pve.memory_pct`, `pve.memory_bytes`, `pve.uptime_seconds`, `pve.backup_age_seconds` (only with a known backup), `pve.ha_state` (label, HA-managed only). `replication/<job>`: `pve.replication_fail_count`, `pve.replication_last_sync_age_seconds`. Eight metrics per guest keep 400 guests under the 4096-tuple cap.
- **R6 "Should run" shape.** The plugin reports `pve.should_run` 1 when `onboot`, HA's requested state is `started`, or the guest is in `expected_running` (by VMID or name), else 0, and `pve.status` as Proxmox states it. Part 2's rule is `pve.should_run == 1 and pve.status != "running"` (one item, two metrics; the rule language has `and`). These are facts, not a verdict.
- **R7 Wire.** `AgentMessage.virtualization_inventory = 5` (`VirtualizationInventory`: check key, time, kind, identity, name, standalone, node name, members, guests, storages, a typed `ProxmoxState`). An older manager acknowledges an unknown body and drops it (`agentapi.process` default arm); an older agent sends none. The scheduler hands the inventory after the round's results; the loop sends it live, or keeps only the latest per check key while disconnected and sends it after the result replay (never buffered history: it is a snapshot).
- **R8 Redaction.** Every string of the inventory except the check key goes through the secrets redactor (names, node and storage names, types, states, identity, UUID, MACs, error), then is cut to its bound; `TestLoopRedactsInventoryBeforeSending` pins it.
- **R9 Cluster identity** (spec): `sha256:<hex of the root CA's DER>` plus `cluster:<name>`, or `node:<name>` for a standalone node, built by the agent; the manager treats it as an opaque key per organization and kind. An agent can only write into its own organization; within it, a node is trusted for what it reports (as for every check).
- **R10 Schema** (migration 00140): `virt_clusters` (org, kind, identity unique per org+kind, name, standalone, `extra` jsonb: quorum, members, HA, Ceph), `virt_nodes` (one per host: cluster, name, check key, `extra` jsonb: version, subscription, updates, replication, quorate as this node saw it, reported_at), `virt_guests` (cluster + guest id unique; node, type, name, status, should_run, ha_state, cpu/memory against limits, uptime, last backup, smbios uuid, macs, link state, matched host), `virt_storages` (node + name: type, shared, active, used, total). RLS like every org table; backup fixture rows. Host delete cascades its node, the node its guests and storages; a cluster left without nodes is hidden at once and deleted by the next inventory of its organization. Inventory writes serialise per organization (`pg_advisory_xact_lock`).
- **R11 Migration** (spec, required). A guest row is keyed by cluster and guest id; whichever node reports it owns it. The reporting node's rows it no longer lists are deleted, and the items of its check key on its host under `qemu/`, `lxc/`, `storage/`, `member/` and `replication/` the inventory does not list are forgotten at once (`checks.ForgetItem`: values, states, discovery row; open alerts close as forgotten — nothing fires). Graph history stays per node (the spec allows it): the cluster view links each guest to its current node. — Cost if wrong: a guest flickers out for one interval if its old node reports before its new one.
- **R12 Linking** (spec rules, both directions; organization-wide pass after each inventory and each facts push of a host that reports `machine_uuid` or `macs`). Candidates: hosts of the organization whose `machine_uuid` matches a VM's SMBIOS UUID, or whose `macs` share one with a container. Two or more candidates: guest `ambiguous`. Several guests whose only candidate is one host: the linked guest stays while it still matches, else the one running guest, else none and the guests are `contested` (the host shows "ambiguous"). Pure function `decideLinks`, table-tested.
- **R13 UUID form.** Lowercase canonical; a VM also matches the form with the first three fields byte-swapped (the SMBIOS < 2.6 quirk), so either encoding links. The spike pins the real form on Linux and Windows.
- **R14 Facts.** `machine_uuid`: Linux `/sys/class/dmi/id/product_uuid`, Windows `Win32_ComputerSystemProduct.UUID` (WMI), lowercased; all-zero, all-F and the well-known placeholder are not reported. `macs`: hardware addresses of up and down interfaces, not loopback and not host-side virtual ones (`veth`, `docker`, `br-`, `virbr`, `cni`, `flannel`, `cali`, `vxlan`, `tap`, `fwbr`, `fwpr`, `fwln`), lowercased, sorted, comma-joined, cut at a whole entry within 512 bytes. `pve_version`: the installed `pve-manager` version from `/var/lib/dpkg/status` (no process start), Linux only.
- **R15 Parameters.** `guests` and `expected_running`: lists of at most 256 entries, each a VMID or a guest name, ≤ 128 bytes without control characters (the existing `noControl` format; a new format would need its TypeScript twin for no gain). `guests` is the ItemParam: a guest item is asked when the list is empty, names its VMID or holds any name (a name cannot be told from an item); every other item is always asked. `expected_running` is listed in `listParamsNotItems`.
- **R16 Hint.** `GET /hosts/{id}/virtualization` says `proxmox_detected` when the host has the `pve_version` fact and no `proxmox` check resolves for it (manager or `agent.yaml`; an unmonitored host resolves none, and its overview shows the monitoring-off hint instead of this section); the SPA's "turn on" creates a host-bound check (key `proxmox`, interval 60 s) through the existing check route (checks.write), then refetches.
- **R17 Access.** Cluster routes and the host section need `hosts.read`, as the spec's "access follows host access".
- **R18 Bounds** (manager refuses an inventory over them, as for facts; the agent cuts first): 2000 guests, 256 storages, 128 members, 256 replication jobs, 32 MACs per guest, names 255 bytes, identity 255.
- **R19 Version skew.** An older agent skips the check and warns per push (existing pattern); it reports neither the new facts nor an inventory, so nothing links or shows. Documented in `docs/upgrades.md`.
- **R21 Templates of the code.** Bulk writes use `jsonb_to_recordset` (sqlc cannot type a multi-array `unnest`); `checks.Store` gains `ItemsOfCheck`; `checks.Service.HostRunsPlugin` reads `ResolveHostWithLocal`. `match_host_id` references `hosts (org_id, id)` with `ON DELETE SET NULL (match_host_id)` (composite tenancy key, PostgreSQL 15+).
- **R20 Backup age only from no-mount storages** (spec): a guest backed up only to NFS or CIFS shows "no backup known". Matching by VMID on a shared PBS datastore is the spec's documented limit.

## Review Focus
- Migration leaves the old node at once, without alerts: `TestRecordInventoryMovesGuestAndForgetsOldItems`, `TestForgetOnlyListedPrefixes` (virt), `TestApplyInventoryMovesGuest` (store).
- No guest twice, no cluster merged by name: `TestIdentitySeparatesSameName`, `TestStandaloneIdentityUsesNodeName` (proxmox), `TestApplyInventoryKeysClusterByIdentity` (store).
- Wrong link worse than none: `TestDecideLinks` (cloned template, restore beside the original, running wins, sticky link, cross-type).
- Secrets never leave the host in the inventory: `TestLoopRedactsInventoryBeforeSending`.
- Older managers and agents: `TestUnknownBodyIsAcknowledged` (agentapi, existing), `TestInventoryWithoutPortIsDropped`.
- Hardened unit, slow or dead storage: `TestBackupsOnlyFromNoMountStorages`, `TestPveshTimeoutIsAnError`, `TestSlowTierCachedFor15Minutes`.
- Not a node: `TestNotAProxmoxNode`.

## Task 1: Spike on a real node — PENDING (procedure only)
Run on one clustered node (with a VM, a container, a stopped guest, an HA guest, Ceph, a replication job, a PBS storage) and one standalone node, as root **inside the agent's unit sandbox**: `systemd-run --wait --pipe -p ProtectSystem=strict -p ReadWritePaths=/etc/pulsix -p ProtectHome=true -p PrivateTmp=true -p ProtectProc=invisible -p NoNewPrivileges=true -p "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK" -p RestrictSUIDSGID=true -- <command>`.
1. `pvesh get /cluster/status --output-format json` — a `node` row with `local: 1`; clustered: a `cluster` row with `name`, `quorate`, `nodes`.
2. `pvesh get /cluster/resources --output-format json` — `qemu`/`lxc` rows (`vmid`, `name`, `node`, `status`, `cpu`, `maxcpu`, `mem`, `maxmem`, `uptime`, `template`, `hastate`), `storage` rows (`storage`, `node`, `status`, `disk`, `maxdisk`, `shared`, `plugintype`); runs in under 2 s; mounts nothing (`findmnt` before and after, in and outside the sandbox, identical).
3. `pvesh get /nodes/$(hostname)/status`, `/cluster/ha/status/current`, `/nodes/$(hostname)/replication`, `/cluster/ceph/status` (Ceph node), `/storage`, `/nodes/$(hostname)/subscription`, `/nodes/$(hostname)/apt/update` — JSON, exit 0, nothing mounted.
4. `pvesh get /nodes/$(hostname)/storage/<pbs-id>/content --content backup --output-format json` and the same for a local `dir` storage — `volid`, `vmid`, `ctime`; note the time taken; confirm `proxmox-backup-client` needs nothing under `/root` (ProtectHome).
5. `cat /etc/pve/pve-root-ca.pem` and `cat /etc/pve/nodes/$(hostname)/qemu-server/<vmid>.conf` — readable (the pmxcfs FUSE mount is visible in the namespace).
6. In a Linux VM: `cat /sys/class/dmi/id/product_uuid`; in a Windows VM: `(Get-CimInstance Win32_ComputerSystemProduct).UUID`; compare with `smbios1: uuid=` of the VM's config — same text, or byte-swapped first three fields (R13).
7. In a container: `ip -o link` MACs against the config's `hwaddr=`.
Record every output (secrets and host names replaced) as `testdata/recorded/*.json` and swap them in; any step that fails or mounts goes back to the owner before release.

## Task 2: Facts `pve_version`, `machine_uuid`, `macs` (`internal/agent/facts`)
- `facts_proxmox.go` (`dpkgVersion`), `machineuuid_{linux,windows,other}.go`, `macs.go`; `Collector.MachineUUID`, `Collector.Interfaces`, `Collector.PVEVersion` providers.
- Tests: `TestPVEVersionFromDpkgStatus`, `TestMachineUUIDNormalised`, `TestMachineUUIDPlaceholdersDropped`, `TestMACsFact`, `TestMACsFactCutAtWholeEntry`.
- [ ] Commit `feat(agent): report pve_version, machine_uuid and macs facts`.

## Task 3: Inventory in the check engine and on the wire (`checks`, `proto`, `internal/agent`)
- `checks.Inventory` (generic model), `InventoryPlugin`, `WithInventorySink`; scheduler calls it after the results sink.
- Proto: `VirtualizationInventory`, `VirtMember`, `VirtGuest`, `VirtStorage`, `ProxmoxState`, `ProxmoxReplication`.
- Loop: `handleInventory` (redact, cut, route or keep latest), sent after the replay in `activateSender`.
- Tests: `TestSchedulerHandsInventoryAfterResults`, `TestLoopSendsInventoryLive`, `TestLoopKeepsLatestInventoryWhileDisconnected`, `TestLoopRedactsInventoryBeforeSending`.
- [ ] Commit `feat(agent): an inventory message next to check results`.

## Task 4: The `proxmox` plugin (`internal/agent/checks/plugins/proxmox`, `internal/checkplugins`)
- `source.go` (Source, exec adapter), `collect.go`, `cluster.go`, `guests.go`, `config.go` (guest config parse), `backups.go`, `cache.go`, `identity.go`, `params.go`; `testdata/*.json` + README (schema-derived).
- Descriptor `proxmox.go`; registry; golden tests; SPA fixture and i18n names/params.
- Tests: `TestCollectClusteredNode`, `TestStandaloneIdentityUsesNodeName`, `TestIdentitySeparatesSameName`, `TestShouldRun`, `TestGuestsFilter`, `TestBackupsOnlyFromNoMountStorages`, `TestSlowTierCachedFor15Minutes`, `TestNotAProxmoxNode`, `TestPveshTimeoutIsAnError`, `TestParseGuestConfig`, descriptor `TestProxmoxParams`, `TestProxmoxItemAsked`.
- [ ] Commit `feat(agent): proxmox check plugin`.

## Task 5: Cluster domain (`internal/virt`, migration 00140, `internal/agentapi`, `internal/checks`)
- Migration, `queries/virt.sql`; `virt.Service` (`RecordInventory`, `HostFactsChanged`, `ListClusters`, `Cluster`, `HostView`), `decideLinks`, `forgetItems`; `checks.Service.ItemsOfCheck`; agentapi `Virt` port; app wiring.
- Tests: `TestValidateInventoryBounds`, `TestDecideLinks`, `TestUUIDMatchesSwapped`, `TestRecordInventoryMovesGuestAndForgetsOldItems`, `TestForgetOnlyListedPrefixes`, store `TestApplyInventory*`, `TestHostDeleteRemovesNode`, agentapi `TestInventoryReachesVirt`, `TestInventoryWithoutPortIsDropped`, `TestFactsRelink`; backup fixture rows.
- [ ] Commit `feat(virt): virtualization clusters from the agents' inventory`.

## Task 6: API (`internal/api`)
- `virt_handlers.go`: `GET /orgs/{org}/clusters`, `GET /orgs/{org}/clusters/{id}`, `GET /orgs/{org}/hosts/{id}/virtualization`.
- Tests: `TestClusterRoutes`, `TestHostVirtualizationRoute` (node, guest, ambiguous, hint).
- [ ] Commit `feat(api): cluster list, cluster view and a host's virtualization`.

## Task 7: SPA
- `features/clusters` (list, view), `features/hosts/HostVirtualizationSection.tsx` on the overview; nav entry; i18n en/de.
- Tests: `ClustersPage.test.tsx`, `ClusterPage.test.tsx`, `HostVirtualizationSection.test.tsx`.
- [ ] Commit `feat(web): clusters and the Proxmox section on the host page`.

## Task 8: Docs
- Backlog 3.133 → in progress with part 1's summary; new row for part 2 (planned); `docs/upgrades.md` (00140, the plugin, the facts, the message).
- [ ] Commit `docs: backlog 3.133 part 1`.
