import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { components } from '../schema.d.ts';

export type NotifyDefaults = components['schemas']['NotifyDefaultsDTO'];
export type SetNotifyDefault = components['schemas']['SetNotifyDefaultBody'];

const orgKey = (org: string) => ['notification-defaults', 'org', org] as const;
const installationKey = ['notification-defaults', 'installation'] as const;
// The person's own matrix shows the defaults as the inherited source, so a
// changed default refreshes it too (backlog 4.44a's key).
const personalKey = ['notification-settings'] as const;

/** useOrgNotificationDefaults is the organization's personal notification
 * defaults (backlog 4.44d). */
export function useOrgNotificationDefaults(org: string) {
  return useQuery({
    queryKey: orgKey(org),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/settings/notification-defaults', { params: { path: { org } } })),
    enabled: !!org,
  });
}

/** useSetOrgNotificationDefault writes one cell; the answer is the whole
 * matrix again, which replaces the cached one. */
export function useSetOrgNotificationDefault(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: SetNotifyDefault) =>
      unwrap(api.PUT('/api/v1/orgs/{org}/settings/notification-defaults', { params: { path: { org } }, body })),
    onSuccess: (doc) => {
      qc.setQueryData(orgKey(org), doc);
      void qc.invalidateQueries({ queryKey: personalKey });
    },
  });
}

/** useInstallationNotificationDefaults is the installation's defaults, for
 * instance administrators. */
export function useInstallationNotificationDefaults() {
  return useQuery({
    queryKey: installationKey,
    queryFn: () => unwrap(api.GET('/api/v1/admin/settings/notification-defaults')),
  });
}

/** useSetInstallationNotificationDefault writes one installation cell. */
export function useSetInstallationNotificationDefault() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: SetNotifyDefault) => unwrap(api.PUT('/api/v1/admin/settings/notification-defaults', { body })),
    onSuccess: (doc) => {
      qc.setQueryData(installationKey, doc);
      void qc.invalidateQueries({ queryKey: ['notification-defaults', 'org'] });
      void qc.invalidateQueries({ queryKey: personalKey });
    },
  });
}
