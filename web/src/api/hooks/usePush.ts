import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { components } from '../schema.d.ts';

export type PushStatus = components['schemas']['PushStatusOutputBody'];
export type PushBrowser = components['schemas']['PushBrowserDTO'];
export type PushTestResult = components['schemas']['PushTestOutputBody'];
export type PersonalPush = components['schemas']['PersonalPushDTO'];
export type RegisterPushBrowser = components['schemas']['RegisterPushBrowserBody'];
export type ConfirmPushBrowser = components['schemas']['ConfirmPushBrowserBody'];

const pushKey = ['push'] as const;

/** usePushStatus is the person's push card (backlog 4.44c): whether push
 * is on for the installation, its key, whether the latest attempt for one
 * of the person's browsers could not reach its push service, and the
 * browsers. */
export function usePushStatus(opts: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: [...pushKey, 'status'],
    queryFn: () => unwrap(api.GET('/api/v1/auth/me/push')),
    enabled: opts.enabled ?? true,
  });
}

function useSetStatus() {
  const qc = useQueryClient();
  return (doc: PushStatus) => {
    qc.setQueryData([...pushKey, 'status'], doc);
    void qc.invalidateQueries({ queryKey: [...pushKey, 'log'] });
  };
}

/** useRegisterPushBrowser turns push on for this browser. */
export function useRegisterPushBrowser() {
  const set = useSetStatus();
  return useMutation({
    mutationFn: (body: RegisterPushBrowser) => unwrap(api.POST('/api/v1/auth/me/push/browsers', { body })),
    onSuccess: set,
  });
}

/** useConfirmPushBrowser tells the server which push subscription this
 * browser holds, with its keys as proof, so it follows the current
 * session (R6, fix round 1, F5). */
export function useConfirmPushBrowser() {
  const set = useSetStatus();
  return useMutation({
    mutationFn: (body: ConfirmPushBrowser) => unwrap(api.POST('/api/v1/auth/me/push/browsers/confirm', { body })),
    onSuccess: set,
  });
}

/** useRemovePushBrowser turns push off for one of the person's browsers. */
export function useRemovePushBrowser() {
  const set = useSetStatus();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/auth/me/push/browsers/{id}', { params: { path: { id } } })),
    onSuccess: set,
  });
}

/** useTestPush sends a test notification to every browser of the person. */
export function useTestPush() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST('/api/v1/auth/me/push/test')),
    onSettled: () => qc.invalidateQueries({ queryKey: pushKey }),
  });
}

/** useNotificationPushes is the person's own push log. */
export function useNotificationPushes(enabled: boolean) {
  return useQuery({
    queryKey: [...pushKey, 'log'],
    queryFn: () => unwrap(api.GET('/api/v1/auth/me/notification-pushes')),
    enabled,
  });
}
