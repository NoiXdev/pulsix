# Proxmox VE fixtures

Each file is what one `pvesh get <path> --output-format json` prints, or one
file the plugin reads. Two kinds:

- **recorded** — taken on a real standalone Proxmox VE 9.1.11 node inside
  the agent unit's sandbox during the spike of 2026-11-27 (plan Task 1),
  then anonymised: node name `pve-node1`, guest names `vm-a`…`vm-e`, IPs
  from 192.0.2.0/24, invented storage server, share, user, iSCSI target,
  MACs, SMBIOS UUIDs, `vmgenid`s, digests, server id, UPID hex fields, task
  pid/pstart and task user. Structure, key names, value types, status
  strings, version strings and error texts are exact (only whole four-part
  private addresses were rewritten; a version such as `creation-qemu=10.1.2`
  is verbatim). The task list is trimmed to the one
  task whose log was recorded.
- **schema-derived** — written from the Proxmox VE API schema
  (`pve-docs/api-viewer/apidoc.js`), the `qm.conf(5)`, `pct.conf(5)`,
  `storage.cfg`, `ha-manager` and `pvesr` documentation, pmxcfs's status
  file layout and Ceph's `ceph status -f json` shape. To be replaced by
  recordings from a cluster.

The root CA certificates are throwaway self-signed certificates made for
these tests in both sets.

## standalone/ — node `pve-node1`, recorded

Four running VMs (100, 101, 103, 104), no containers, no cluster, HA, Ceph
or replication; a local `dir` storage and a CIFS backup storage
(`nas-backups`) that the plugin never lists — its backups show in the task
history.

| file | source | kind |
|---|---|---|
| `cluster_resources.json` | `/cluster/resources` | recorded |
| `node_status.json` | `/nodes/{node}/status` | recorded |
| `storage.json` | `/storage` | recorded |
| `subscription.json` | `/nodes/{node}/subscription` | recorded |
| `apt_update.json` | `/nodes/{node}/apt/update` | recorded |
| `content_local.json` | `/nodes/{node}/storage/local/content --content backup` | recorded |
| `content_nas-backups.json` | the same for the CIFS storage (recorded, never read by the plugin) | recorded |
| `qemu-<vmid>.conf` | `/etc/pve/nodes/{node}/qemu-server/<vmid>.conf` | recorded |
| `tasks.json` | `/nodes/{node}/tasks --typefilter vzdump --source archive --since … --limit 1000` | recorded (trimmed) |
| `tasklog_<upid>.json` | `/nodes/{node}/tasks/{upid}/log --start N --limit 5000` (`:` in the UPID as `_`; recorded with `--limit 100000`) | recorded |
| `members.json` | `/etc/pve/.members` (not recorded by the spike) | schema-derived |
| `loadavg` | `/proc/loadavg` | schema-derived |
| `pve-root-ca.pem` | `/etc/pve/pve-root-ca.pem` | throwaway |

Recorded answers used as literals in the tests: `/cluster/ceph/status` on a
node without Ceph fails with `binary not installed: /usr/bin/ceph-mon`;
`/nodes/{node}/replication` fails in the sandbox with `cfs-lock
'file-replication_cfg' error: got lock request timeout` (why the plugin
reads the replication files instead).

## clustered/ — node `pve1` of cluster `lab`, schema-derived

Three nodes (`pve3` offline), a running VM, a stopped VM, an HA VM in
error, a container under HA, a template, Ceph, two replication jobs, a
Proxmox Backup Server storage and a backup task history (a multi-guest job
to NFS with one failure, a single-guest success, a failure and a running
task). Everything here is **schema-derived**: cluster, HA, Ceph, PBS, LXC,
stopped guests and replication jobs were not on the spike's node.

| file | source |
|---|---|
| `members.json` | `/etc/pve/.members` |
| `cluster_resources.json` | `/cluster/resources` |
| `node_status.json` | `/nodes/{node}/status` |
| `ha_resources.cfg` | `/etc/pve/ha/resources.cfg` |
| `replication.cfg` | `/etc/pve/replication.cfg` |
| `pve-replication-state.json` | `/var/lib/pve-manager/pve-replication-state.json` |
| `ceph.conf` | `/etc/pve/ceph.conf` and `/etc/ceph/ceph.conf` |
| `ceph_status.json` | `/cluster/ceph/status` |
| `storage.json` | `/storage` |
| `subscription.json`, `apt_update.json` | `/nodes/{node}/subscription`, `/nodes/{node}/apt/update` |
| `content_<storage>.json` | `/nodes/{node}/storage/{storage}/content --content backup` |
| `tasks.json`, `tasklog_<upid>.json` | the task list and one job's log |
| `qemu-<vmid>.conf`, `lxc-<vmid>.conf` | the guests' configurations |
| `loadavg` | `/proc/loadavg` |
| `pve-root-ca.pem` | throwaway |

The plugin's adapter (`source.go`) hands pvesh's output and the files
through untouched, so a recording replaces a file here one for one.
