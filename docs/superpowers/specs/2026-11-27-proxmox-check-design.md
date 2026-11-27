# Proxmox VE monitoring (backlog 3.133)

Status: draft for owner approval, 2026-11-27.

## Intent

Proxmox VE runs both in our own infrastructure and on site at customers.
Today Pulsix sees a Proxmox node only as a Linux box: CPU, memory, disks,
ZFS and SMART. What it cannot see is the Proxmox state that matters:

- Is the cluster quorate?
- Is every node online?
- Are the storages active, and how full are they?
- Which guests (VMs and containers) run where?
- Is a guest down that should run?
- When did each guest last get a backup?

The goal is to answer those questions at a glance, alert on the ones that
need a person, and keep the picture right while guests move between nodes.

## Goals

- A `proxmox` check plugin on the agent that reads the node's local Proxmox
  state and reports it.
- Pulsix knows **clusters**. Nodes of the same cluster are grouped
  automatically; the operator configures nothing for that.
- A **cluster view** shows nodes, guests with the node they currently run
  on, storages, and the Proxmox-specific cluster state (quorum, HA, Ceph,
  replication).
- On the node's host page, **guests are rows under the node**.
- A guest whose machine runs its own Pulsix agent is **linked both ways**
  with that host: the guest row links to the guest's host page, and that
  host page says "runs on node X in cluster Y".
- **Default alerts** (seeded rules, see "Default alerts").
- A **migration is not an alarm** and not a gap: a guest moving from node A
  to node B shows up on B and leaves A.

## Non-goals

- No Proxmox actions: no start, stop, migrate, snapshot or backup from
  Pulsix.
- No VMware, Hyper-V or other platform now. The data model is built so one
  can be added later (see "Generic cluster model"), but only Proxmox is
  built.
- No per-guest history beyond what checks already keep: guest metrics are
  ordinary check metrics with the usual graphs and retention, nothing more.
- No manual linking of a guest to a host in this round; the link is
  automatic only.
- No monitoring inside a guest from the node. Watching a VM's own services,
  disks or processes needs its own agent in the VM, as today.
- No Proxmox Backup Server monitoring as its own product; PBS is only read
  as a backup storage to learn each guest's last backup.

## Anti-goals (a failure even if it works)

- A guest showing up twice, or an alarm firing, because it migrated.
- A cluster-wide alarm (quorum, Ceph) firing once per node instead of once
  per cluster.
- Two different clusters merged into one because they share a name.
- A guest linked to the wrong Pulsix host.
- A new credential the operator has to create in Proxmox before anything
  works.

## Owner decisions (2026-11-27)

1. **Scope:** monitor both the Proxmox state and the machines (guests).
   Proxmox runs both in our infrastructure and at customers.
2. **Guests are rows under their node.** Monitoring inside a VM needs its
   own agent there. A node and a guest host that has its own agent refer to
   each other.
3. **An agent on every node.**
4. **Pulsix knows clusters.** A VMID is unique within a Proxmox cluster, so
   a guest that changes node is the same guest; a migration is a move.
5. **Generic cluster model**, with only Proxmox built.
6. **Default alerts** as proposed (see "Default alerts"): quorum or node
   lost, storage inactive or over 85 / 95 %, a guest that should run runs
   nowhere, backup older than 2 days, HA errors; pending updates are shown,
   not alerted on.
7. The remaining playback was approved as a whole ("dann los"): local
   access through `pvesh` as root without an API token, the check assigned
   like any other check with a hint on the host page, per-node reporting
   with one cluster-wide row, automatic VM link by SMBIOS UUID and container
   link by MAC address, Ceph health and replication jobs where present,
   backup age from the storages' backup entries, polled about every 15
   minutes.
8. **Cluster alerts are their own alert subject** (asked after the builder
   check). Today every alert belongs to one host (`alerts.host_id` is NOT
   NULL, `00049_alerts.sql`), and routes and maintenance windows are looked
   up by host (`internal/alertroutes/follow_escalate.go`). The owner chose
   a cluster as a real alert subject over pinning cluster alarms to one
   chosen node. See "Cluster alerts".
9. **Close the NFS/CIFS backup gap** (asked after part 1 was built). A
   guest backed up only to a storage that needs a mount must still get a
   backup age. Read without mounting: the node's backup task history
   (vzdump tasks) in addition to the non-mounting storage listings. The
   newest successful backup from either source wins.
10. **Part 1 reaches main only after the spike ran on a real Proxmox
    node**, and its fixtures are replaced by recorded ones.

## Generic cluster model

Pulsix gains a **virtualization cluster** with a **kind**. Only `proxmox`
exists now; `vmware` or `hyperv` could follow.

- **Cluster:** organization, kind, an identity key, a display name.
- **Node:** a cluster member, tied to the Pulsix host whose agent reports
  it.
- **Guest:** an ID unique within the cluster (the VMID for Proxmox), a
  type (`qemu` or `lxc` for Proxmox), name, state, the node it is on now,
  CPU and memory use against limits, last backup time, and the identifiers
  used for linking (SMBIOS UUID, MAC addresses).
- **Storage:** a name, per node: active or not, used and total.

The cluster view, the guest rows, "should run" and the alerts work on these
common fields only. Kind-specific state (quorum, HA, subscription, Ceph,
replication) hangs on the cluster or node as the kind's own extra data and
has its own panel in the view.

*My call:* a later VMware would most likely read vCenter rather than run an
agent per ESXi host. The model must not assume that every node has an
agent; for Proxmox every node does.

## Reading Proxmox on the node

- The agent runs as root on Linux (`deploy/agent/systemd/pulsix-agent.service`).
  The plugin reads the local Proxmox API through `pvesh … --output-format json`.
  No API token, no Proxmox user, nothing to set up in Proxmox. *(Owner
  approved; this also settles the backlog's PVEAuditor question.)*
- **Hardened service unit.** The agent's unit
  (`deploy/agent/systemd/pulsix-agent.service`) runs with
  `ProtectSystem=strict`, `ProtectHome` and its own mount namespace. Some
  Proxmox calls (a storage's status, listing its content) activate the
  storage first, which for NFS or CIFS means mounting it. Inside the
  sandbox that would fail, or mount where the host cannot see it, or hang
  on a dead NFS server. *My call:* the unit is not loosened. The plugin
  uses sources that never activate a storage: `/cluster/resources`
  (pvestatd's view, filtered to this node) for guest and storage state,
  and backup listings only from storages that need no mount (Proxmox
  Backup Server, local directories). **The plan's first task is a spike on
  a real Proxmox node** under the real unit that confirms every call works
  there, including the pmxcfs socket under `/run`. If a call cannot work
  without a unit change, the plan says so and comes back to the owner
  before building on it.
- Each node reports:
  - **itself:** Proxmox version, CPU, memory and load as Proxmox sees them,
    subscription state, number of pending package updates;
  - **its own guests:** the guests whose configuration lives on this node.
    In Proxmox each guest belongs to exactly one node at a time, stopped or
    running, so every guest is reported exactly once per cluster;
  - **the storages it sees**, each with active, used and total. A shared
    storage is reported by every node that sees it, because one node can
    lose an NFS mount the others still have;
  - **cluster-wide state:** cluster name, quorum, member count and members
    online, HA state, Ceph health (when Ceph is set up) and replication jobs
    (when there are any).
- **Cluster identity.** *My call:* the cluster's identity key is the
  SHA-256 fingerprint of the cluster's root CA certificate
  (`/etc/pve/pve-root-ca.pem`) **together with the cluster name**. Every
  node of a cluster shares both. The fingerprint alone is not enough: a
  node separated from its cluster without reinstalling (Proxmox admin
  guide, pvecm, "Separate a Node Without Reinstalling") and a cloned
  install keep the old CA. The name is also the display name. A standalone
  node is a cluster of one, keyed by fingerprint plus node name and named
  after the node.
- **Backups.** The last backup per guest comes from the backup entries
  (`content backup`) of the storages the node sees that need no mount (see
  above), Proxmox Backup Server storages included. Listing them can be
  slow, so the plugin refreshes it about every 15 minutes and reports the
  cached age in between.
  *My call, a known limit:* backups are matched by VMID. When several
  clusters share one Proxmox Backup Server datastore without namespaces,
  another cluster's VM 100 makes ours look backed up. The user docs say so
  and recommend one namespace per cluster, as Proxmox does.
- **Not a Proxmox node.** The check assigned to a host that is not a
  Proxmox node reports one collection error, "not a Proxmox VE node",
  rather than nothing.
- **Plugin parameters** (validated on the manager like every plugin's):
  - `guests`: optional filter of the guests to report (by VMID or name);
  - `expected_running`: optional list of guests that must run, in addition
    to the automatic rule below.

## Guests that should run

A guest **should run** when any of these holds:

- it starts on boot (`onboot`);
- HA manages it with the requested state "started";
- it is listed in the check's `expected_running`.

A guest that should run and is not running is an alert. Because each guest
is reported only by the node that owns it, this is decided per node, and a
guest in the middle of a migration is never "running nowhere". A node that
is down is covered by the node alarm, and its agent's own offline alert,
not by one alert per guest.

*Left to the builder:* plugins never judge (`internal/agent/checks/plugin.go`),
so the plugin reports the facts (state, onboot, HA requested state, listed
in `expected_running`), and a rule decides. The builder picks the metric
shape that lets a seeded rule express "should run and is not running".

## Migration

- A guest is identified by cluster plus VMID. When it moves from node A to
  node B, the cluster view shows it on B, once.
- The guest's row and its items leave node A as soon as A's inventory no
  longer lists the guest. This is required, not optional. Automatic item
  expiry (`PULSIX_ITEM_EXPIRY`, backlog 3.12b) defaults to 168 h, so
  without it a migrated guest would linger on the old node for a week.
  Worse, a busy node's leftovers would eventually fill the cap of 4096
  values per host (`internal/checks/samples.go`), and new guests' values
  would then be dropped silently. Leaving must not raise an alert. The
  inventory is authoritative for which guests a node has. *Left to the
  builder:* the mechanism, for example forgetting the guest's items on
  that host when the inventory drops it.
- Guest metrics keep their history per guest across the move. *My call:*
  if keeping one graph across nodes costs more than it is worth, the
  builder may keep the history per node and say so in the plan.

## Linking a guest to its own Pulsix host

- **VMs:** Proxmox gives each VM an SMBIOS UUID (`smbios1: uuid=…`). Inside
  the VM it is the machine's product UUID: `/sys/class/dmi/id/product_uuid`
  on Linux, which root can read, and `Win32_ComputerSystemProduct.UUID` on
  Windows. The agent reports it as a new fact, `machine_uuid`. The node
  reports it for each of its VMs.
- **Containers (LXC)** have no SMBIOS UUID. The node reports each
  container's MAC addresses from its network configuration. The agent in
  the container reports its MAC addresses as a new fact, `macs`.
- **The match:** the manager links a guest to a host of the **same
  organization** when the UUID matches, or, for a container, a MAC matches.
  A wrong link is worse than none:
  - **Two hosts match one guest** (a cloned template): no link, and the
    guest row shows "ambiguous".
  - **Two guests match one host** (a restored or disaster-recovery copy
    keeps the VM's SMBIOS UUID by default). *My call:* the link stays
    where it is while that guest still matches. Otherwise it goes to the
    one running match. With no single running match, there is no link, and
    the host shows "ambiguous". This keeps a test restore from flipping the
    production VM's link.
- **Where it shows:** the guest row links to the host. The host page shows
  "runs on node X in cluster Y", following the guest when it migrates.
- *Risk for the builder:* SMBIOS UUIDs have a known byte-order quirk in
  their first three fields. The comparison must use the form both sides
  actually produce; pin it with fixtures from a real Proxmox VM on Linux
  and Windows.

## Default alerts

Seeded rules, visible and editable like every other seeded rule
(`internal/rules/seed.go`), with a backfill migration for existing
organizations. Pulsix has the severities warn and crit; what the owner
called a "hint" (Hinweis) is warn.

| Condition | Severity |
|---|---|
| Cluster not quorate | crit |
| A cluster member node offline | crit |
| Storage not active | crit |
| Storage used ≥ 85 % (clears below 80 %) | warn |
| Storage used ≥ 95 % (clears below 90 %) | crit |
| Guest should run and is not running | crit |
| Last backup older than 2 days | warn |
| HA resource in an error state | crit |
| Ceph health WARN | warn |
| Ceph health ERR | crit |
| Replication job failed | crit |

- **Pending updates:** shown on the node, no seeded rule. The operator can
  add one.
- **Where each alert belongs** (see "Cluster alerts"):
  - **The offline node itself:** "member node offline", so that node's own
    maintenance window mutes it during a planned reboot.
  - **The node:** a storage not active on that node, and usage of a
    storage that is local to it.
  - **The cluster:** quorum, HA, Ceph, replication, and usage of a shared
    storage. A full shared storage alerts once, not once per node.
  - **The cluster, keyed by guest:** guest alerts ("should run", backup
    age). *My call:* a guest alert does not end and fire again when the
    guest migrates.
- **A guest that never had a backup** reports no backup age and raises no
  backup alert. The guest row says "no backup". *My call:* guests left out
  of backups are usually left out on purpose.

## Cluster alerts

- An alert's subject is either a host, as today, or a cluster. A cluster
  alert carries the cluster and, where it concerns one, the guest or
  storage as its item.
- Cluster alerts behave like host alerts in everything else: rules, the
  alert list, acknowledgement, escalation, notifications and history.
- **Alert routes** can select clusters: all clusters, or chosen ones.
  *Left to the builder:* how this sits next to the routes' host selection.
  An existing route must keep exactly what it matches today. Whether an
  existing catch-all route also catches cluster alerts is the plan's call,
  argued from the routes code. The default must not leave a cluster alert
  silently undelivered.
- **Maintenance windows** can cover a cluster. A guest alert is also
  muted by a window covering the node the guest is on at that moment.
- **When nodes disagree:** a cluster-wide condition fires when any node
  reports it. In a split brain, for example, the minority side reports no
  quorum. The alert shows which nodes reported what. *My call:* missing a
  real quorum loss is worse than an alarm during a split brain.
- **Rule evaluation:** rules evaluate per host today. *Left to the
  builder:* how cluster-scoped rules see the cluster's merged state. The
  seeded rules of "Default alerts" must be expressible and editable like
  the others.
- **Schema:** the change stays additive under `docs/upgrades.md`. If that
  rule rules out relaxing `alerts.host_id`, the plan picks an additive
  shape and argues it.

## Turning it on

- The check is assigned like any other check (organization, group or host
  binding). It is not seeded for every host.
- The agent reports a new fact, `pve_version`, on a Proxmox node. When a
  host has that fact and no `proxmox` check, its host page shows a hint:
  "Proxmox VE detected – turn on Proxmox monitoring?". Accepting it adds a
  host-bound `proxmox` check.
- An older agent does not know the plugin. The builder follows the
  existing pattern for a plugin an agent does not support yet.

## GUI

- **Cluster list and cluster view.** The view has these panels:
  - **Nodes:** each with its online state, Proxmox version, pending
    updates and a link to its host page.
  - **Guests:** type, VMID, name, state, current node, CPU and memory
    against limits, last backup, and the link to the guest's own host.
  - **Storages:** per node, active, used and total.
  - **Proxmox:** quorum, HA, Ceph and replication.
- **Node host page:** a Proxmox section with the cluster link and its guests
  as rows.
- **Guest host page** (a guest with its own agent): the line "runs on node X
  in cluster Y".
- Placement in the navigation, layout and wording follow the existing GUI.
  The builder decides them.
- Access follows host access. Whoever may see a node's host may see its
  cluster. The cluster's guests are the node's guests.

## Data and wire

- *My call:* the inventory (cluster identity, nodes, guests with their
  linking identifiers, storages) does not fit the check observation
  model (item, metric, one value). It travels as its own additive agent
  message next to the check results. The metrics (guest CPU, storage usage,
  quorum and the like) stay ordinary check observations, so rules, graphs
  and retention work unchanged. The builder may choose another additive
  shape if the plan argues it.
- New tables for clusters, nodes, guests and storages are additive. Each
  new table needs a backup round-trip fixture row (`internal/backup`).
- Deleting a host removes its node from the cluster. A cluster without
  nodes disappears.

## Constraints

- Migrations are additive only (`docs/upgrades.md`).
- Proto changes are additive. An older manager ignores the new message,
  and an older agent sends nothing.
- Secrets never leave the host. The plugin reads no secret. The
  redaction of 3.132 (`internal/agent/redact.go`) covers check results,
  probe results and facts. **The new inventory message must be redacted
  the same way**, and a test pins it.
- Tests never touch a real Proxmox: `pvesh` sits behind a provider
  interface with JSON fixtures recorded from a real node (VM, container,
  stopped guest, HA guest, Ceph, a replication job, a PBS storage, a
  standalone node).
- Public docs never name the tech stack.

## Documentation

- **User docs:** a new page for Proxmox monitoring that covers:
  - turning it on;
  - what it reports;
  - "should run";
  - the default alerts;
  - linking guests (UUID, MAC, what "ambiguous" means);
  - that monitoring inside a VM needs its own agent.
- **Agent configuration reference:** the new facts.
- **Changelog:** an entry under Unreleased.

## Left to the builder

- The package layout of the plugin and of the manager's cluster domain.
- Which `pvesh` paths to call, and how to cache them inside the 60 s
  default interval.
- Item and metric names. *Suggestion:* items `node`, `storage/<name>`,
  `qemu/<vmid>` and `lxc/<vmid>`, and metrics prefixed `pve.`.
- The rule shape for "should run" and for alerting once per cluster.
- How a migrated guest leaves the old node promptly.
- The exact GUI.

## Open questions

None at the time of writing.
