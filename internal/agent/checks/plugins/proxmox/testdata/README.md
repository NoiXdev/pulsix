# Proxmox VE fixtures — schema-derived, not recorded

These files were **not recorded on a real Proxmox VE node**. No node was
available when the plugin was built (backlog 3.133, plan
`docs/superpowers/plans/2026-11-27-proxmox-part1-3.133.md`, Task 1). They
were written from the Proxmox VE API schema (the API viewer,
`pve-docs/api-viewer/apidoc.js`), the `qm.conf(5)`, `pct.conf(5)` and
`storage.cfg` documentation, and Ceph's `ceph status -f json` shape. pvesh
prints booleans as `0`/`1` and the load average as strings; the fixtures do
the same. The root CA certificates are throwaway self-signed certificates
made for these tests.

Each file is what one `pvesh get <path> --output-format json` prints, or one
file read from `/etc/pve`:

| file | source |
|---|---|
| `cluster_status.json` | `/cluster/status` |
| `cluster_resources.json` | `/cluster/resources` |
| `node_status.json` | `/nodes/{node}/status` |
| `ha_status.json` | `/cluster/ha/status/current` |
| `replication.json` | `/nodes/{node}/replication` |
| `ceph_status.json` | `/cluster/ceph/status` |
| `storage.json` | `/storage` |
| `subscription.json` | `/nodes/{node}/subscription` |
| `apt_update.json` | `/nodes/{node}/apt/update` |
| `tasks.json` | `/nodes/{node}/tasks --typefilter vzdump --source archive --since … --limit 1000` |
| `tasklog_<upid>.json` | `/nodes/{node}/tasks/{upid}/log --limit 100000` (`:` in the UPID as `_`) |
| `content_<storage>.json` | `/nodes/{node}/storage/{storage}/content --content backup` |
| `pve-root-ca.pem` | `/etc/pve/pve-root-ca.pem` |
| `qemu-<vmid>.conf`, `lxc-<vmid>.conf` | `/etc/pve/nodes/{node}/qemu-server/<vmid>.conf`, `…/lxc/<vmid>.conf` |

`clustered/` is node `pve1` of the three-node cluster `lab` (`pve3`
offline) with a running VM, a stopped VM, an HA VM in error, a container,
a template, Ceph, two replication jobs, a Proxmox Backup Server storage and a backup
task history (a multi-guest job to NFS with one failure, a single-guest success, a failure
and a running task).
`standalone/` is the standalone node `lab` (deliberately the same name as
the cluster above).

The spike (Task 1 of the plan) replaces them with recordings from a real
node, file for file, under `recorded/`; the plugin's adapter
(`source.go`) hands pvesh's output through untouched, so only these files
change.
