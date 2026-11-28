import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';

/** useClusters lists the organization's virtualization clusters (backlog 3.133). */
export function useClusters(org: string, enabled = true) {
  return useQuery({
    queryKey: ['clusters', org],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/clusters', { params: { path: { org } } })),
    enabled: !!org && enabled,
  });
}

/** useCluster reads one cluster: its nodes, guests, storages and Proxmox state. */
export function useCluster(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['clusters', org, id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/clusters/{id}', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
  });
}

/** useHostVirtualization reads a host's node and guests, the guest the host
 * runs in, and whether to offer turning Proxmox monitoring on. */
export function useHostVirtualization(org: string, hostId: string, enabled = true) {
  return useQuery({
    queryKey: ['host-virtualization', org, hostId],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/hosts/{id}/virtualization', { params: { path: { org, id: hostId } } })),
    enabled: !!org && !!hostId && enabled,
  });
}

/** useTurnOnProxmox adds the host-bound proxmox check the hint offers. */
export function useTurnOnProxmox(org: string, hostId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/api/v1/orgs/{org}/checks', {
          params: { path: { org } },
          body: { key: 'proxmox', plugin: 'proxmox', interval_seconds: 60, binding_kind: 'host', host_id: hostId },
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['host-virtualization', org, hostId] });
      void qc.invalidateQueries({ queryKey: ['checks', org] });
    },
  });
}

/** useDeleteCluster deletes a cluster no node reports into any more, with
 * its alert history, routes and windows (backlog 3.133a fix round 2). */
export function useDeleteCluster(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/orgs/{org}/clusters/{id}', { params: { path: { org, id } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['clusters', org] });
      void qc.invalidateQueries({ queryKey: ['alerts', org] });
    },
  });
}
