import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { components } from '../schema.d.ts';
import { PENDING_POLL_MS } from './useRunRequests.ts';

export type InboxItem = components['schemas']['InboxItemDTO'];
export type InboxOther = components['schemas']['InboxOtherDTO'];
export type NotifyEvent = InboxItem['event'];
export type NotifySettings = components['schemas']['NotifySettingsOutputBody'];
export type NotifyCell = components['schemas']['NotifyCellDTO'];
export type NotifyScope = components['schemas']['NotifyScopeDTO'];
export type NotifyOrg = components['schemas']['NotifyOrgDTO'];
export type NotifyKind = NotifyCell['kind'];
export type NotifyValue = NotifyCell['value'];
export type SetNotifyCell = components['schemas']['SetNotifyCellBody'];

/** The bell's count is refreshed at the cadence of the navigation's other
 * polls (backlog 2.148), and like them pauses while the tab is hidden. */
export const INBOX_POLL_MS = PENDING_POLL_MS;

const inboxKey = (org: string) => ['inbox', org] as const;

/** useInboxCounts is the bell's badge for the organization open in the
 * tab: its unread notifications and the other organizations with some
 * (backlog 4.44a, R13–R14). A failed read shows no badge. */
export function useInboxCounts(org: string, opts: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: [...inboxKey(org), 'counts'],
    queryFn: () => unwrap(api.GET('/api/v1/auth/me/notifications/unread', { params: { query: { org } } })),
    enabled: !!org && (opts.enabled ?? true),
    refetchInterval: INBOX_POLL_MS,
  });
}

/** useInboxList is the bell's list, read only while the list is open. */
export function useInboxList(org: string, enabled: boolean) {
  return useQuery({
    queryKey: [...inboxKey(org), 'list'],
    queryFn: () => unwrap(api.GET('/api/v1/auth/me/notifications', { params: { query: { org } } })),
    enabled: !!org && enabled,
  });
}

/** useMarkRead marks one notification read (opening it). */
export function useMarkRead(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/api/v1/auth/me/notifications/{id}/read', { params: { path: { id } } })),
    onSettled: () => qc.invalidateQueries({ queryKey: inboxKey(org) }),
  });
}

/** useMarkAllRead marks every notification of the organization read. */
export function useMarkAllRead(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST('/api/v1/auth/me/notifications/read-all', { params: { query: { org } } })),
    onSettled: () => qc.invalidateQueries({ queryKey: inboxKey(org) }),
  });
}

const settingsKey = ['notification-settings'] as const;

/** useNotificationSettings is the person's own notification matrix. */
export function useNotificationSettings() {
  return useQuery({
    queryKey: settingsKey,
    queryFn: () => unwrap(api.GET('/api/v1/auth/me/notification-settings')),
  });
}

/** useSetNotificationCell writes one cell; the answer is the whole
 * document again, which replaces the cached one. */
export function useSetNotificationCell() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: SetNotifyCell) => unwrap(api.PUT('/api/v1/auth/me/notification-settings', { body })),
    onSuccess: (doc) => qc.setQueryData(settingsKey, doc),
  });
}

export type PersonalMail = components['schemas']['PersonalMailDTO'];

/** useNotificationMails is the person's own log of notification e-mails
 * (backlog 4.44b): time, subject and whether each went. */
export function useNotificationMails(enabled: boolean) {
  return useQuery({
    queryKey: ['notification-mails'],
    queryFn: () => unwrap(api.GET('/api/v1/auth/me/notification-mails')),
    enabled,
  });
}
