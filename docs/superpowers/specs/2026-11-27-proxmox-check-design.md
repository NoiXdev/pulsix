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
  (`/etc/pve/pve-root-ca.pem`). Every node of a cluster shares it, and two
  clusters never do, even when both are named `pve`. The cluster name is
  only the display name. A standalone node is a cluster of one, keyed the
  same way and named after the node.
- **Backups.** The last backup per guest comes from the backup entries
  (`content backup`) of the storages the node sees, Proxmox Backup Server
  storages included. Listing them can be slow, so the plugin refreshes it
  about every 15 minutes and reports the cached age in between.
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
- The guest's row leaves node A's host page as soon as A no longer
  reports it. It must not linger there as "no longer reported" for a day,
  and it must not raise an alert. *Left to the builder:* how this squares
  with the item ageing of backlog 3.55. The inventory is authoritative for
  which guests a node has.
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
  An ambiguous match, such as two hosts with the same UUID from a cloned
  template, links nothing and shows "ambiguous" on the guest row. A wrong
  link is worse than none.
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
- **One alert per cluster for cluster-wide state.** Quorum, member offline,
  HA and Ceph are reported by every node. They must alert once for the
  cluster, not once per node. *Left to the builder:* how that fits the
  rule engine, which today evaluates per host. The cluster view must show
  which node reported what when the nodes disagree, for example in a split
  brain.
- **A guest that never had a backup** reports no backup age and raises no
  backup alert. The guest row says "no backup". *My call:* guests left out
  of backups are usually left out on purpose.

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
- Secrets never leave the host. The plugin reads no secret, and the
  redaction of 3.132 applies to its errors like any other.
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
