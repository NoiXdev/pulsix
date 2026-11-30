import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';

/** Rollout links and the devices they enrolled (backlog 3.137b). */

function useInvalidate(org: string) {
  const qc = useQueryClient();
  return () => {
    void qc.invalidateQueries({ queryKey: ['rollout-links', org] });
    void qc.invalidateQueries({ queryKey: ['rollout-devices', org] });
    // An approval turns a host's monitoring on, a rejection removes the
    // host and its agent.
    void qc.invalidateQueries({ queryKey: ['agents', org] });
    void qc.invalidateQueries({ queryKey: ['hosts', org] });
  };
}

/** useRolloutStatus says whether rollout links work on this manager. */
export function useRolloutStatus(org: string, enabled = true) {
  return useQuery({
    queryKey: ['rollout-status', org],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/rollout', { params: { path: { org } } })),
    enabled: !!org && enabled,
  });
}

export function useRolloutLinks(org: string, enabled = true) {
  return useQuery({
    queryKey: ['rollout-links', org],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/rollout-links', { params: { path: { org } } })),
    enabled: !!org && enabled,
    refetchInterval: 30_000,
  });
}

export type RolloutLinkInput = {
  name: string;
  display_name: string;
  zone_id: string;
  tags?: { key: string; value: string }[];
  needs_approval: boolean;
  allow_probing: boolean;
  max_devices: number;
  expires_at: string;
};

export function useCreateRolloutLink(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (body: RolloutLinkInput) => unwrap(api.POST('/api/v1/orgs/{org}/rollout-links', { params: { path: { org } }, body })),
    onSuccess: invalidate,
  });
}

export function useRevokeRolloutLink(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/api/v1/orgs/{org}/rollout-links/{id}/revoke', { params: { path: { org, id } } })),
    onSuccess: invalidate,
  });
}

/** useWaitingDevices lists the devices waiting for approval; refreshed every
 * 30 s like the agents, so a new one shows up without a reload. */
export function useWaitingDevices(org: string, enabled = true) {
  return useQuery({
    queryKey: ['rollout-devices', org],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/rollout-devices', { params: { path: { org } } })),
    enabled: !!org && enabled,
    refetchInterval: 30_000,
  });
}

export function useDecideDevice(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: ({ hostId, approve }: { hostId: string; approve: boolean }) =>
      approve
        ? unwrap(api.POST('/api/v1/orgs/{org}/rollout-devices/{hostId}/approve', { params: { path: { org, hostId } } }))
        : unwrap(api.POST('/api/v1/orgs/{org}/rollout-devices/{hostId}/reject', { params: { path: { org, hostId } } })),
    onSuccess: invalidate,
  });
}
