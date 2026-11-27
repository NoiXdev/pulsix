import type { ClusterSummary, ClusterView, Guest } from '../../api/types.ts';

export const org = (role: string) => ({ org: { id: 'o', name: 'Acme', slug: 'acme', role, created_at: '' } });

export const lab: ClusterSummary = {
  id: 'c1', kind: 'proxmox', name: 'lab', standalone: false, nodes: 2, members: 3, members_online: 2,
  guests: 3, guests_running: 2, quorate: true, updated_at: '2026-11-27T10:00:00Z',
};

export const solo: ClusterSummary = {
  id: 'c2', kind: 'proxmox', name: 'edge', standalone: true, nodes: 1, members: 1, members_online: 1,
  guests: 1, guests_running: 1, quorate: null, updated_at: '2026-11-27T10:00:00Z',
};

export const web: Guest = {
  id: '101', type: 'qemu', name: 'web01', status: 'running', should_run: true, cpu: 0.125, cpus: 4, memory_bytes: 2147483648,
  memory_max_bytes: 8589934592, uptime_seconds: 3600, last_backup: '2026-11-26T22:00:00Z', node_host_id: 'h1', node_name: 'pve1',
  link: 'linked', linked_host_id: 'h9', linked_host_name: 'web01.acme', reported_at: '2026-11-27T10:00:00Z',
};

export const haDb: Guest = {
  id: '104', type: 'qemu', name: 'ha-db', status: 'stopped', should_run: true, ha_state: 'error', cpu: 0, cpus: 2, memory_bytes: 0,
  memory_max_bytes: 4294967296, uptime_seconds: 0, last_backup: null, node_host_id: 'h1', node_name: 'pve1', link: 'ambiguous',
  linked_host_id: null, reported_at: '2026-11-27T10:00:00Z',
};

export const ct: Guest = {
  id: '203', type: 'lxc', name: 'db', status: 'running', should_run: false, cpu: 0.02, cpus: 2, memory_bytes: 536870912,
  memory_max_bytes: 1073741824, uptime_seconds: 7200, last_backup: null, node_host_id: 'h2', node_name: 'pve2', link: 'none',
  linked_host_id: null, reported_at: '2026-11-27T10:00:00Z',
};

export const labView: ClusterView = {
  cluster: lab,
  nodes: [
    { name: 'pve1', online: true, host_id: 'h1', host_name: 'pve1.acme', state: { version: '8.2.4', updates_pending: 2, quorate: true, replication: [{ id: '101-0', guest: '101', target: 'pve2', fail_count: 3 }] } },
    { name: 'pve2', online: true, host_id: 'h2', host_name: 'pve2.acme', state: { version: '8.2.4', updates_pending: null, quorate: true, replication: [] } },
    { name: 'pve3', online: false, host_id: null, state: { updates_pending: null, quorate: false, replication: [] } },
  ],
  guests: [web, haDb, ct],
  storages: [
    { node_host_id: 'h1', node_name: 'pve1', name: 'local', type: 'dir', shared: false, active: true, used_bytes: 25, total_bytes: 100 },
    { node_host_id: 'h1', node_name: 'pve1', name: 'nfs', type: 'nfs', shared: true, active: false, used_bytes: 0, total_bytes: 0 },
  ],
  proxmox: { quorate: true, ha_resources: 2, ha_errors: 1, ceph_health: 'HEALTH_WARN', reported_by: 'pve1', reported_at: '2026-11-27T10:00:00Z' },
};
