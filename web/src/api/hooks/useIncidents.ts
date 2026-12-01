import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { IncidentCreateInput, IncidentSettingsInput, IncidentStatus } from '../types.ts';

/** Incidents on status pages (plan 5B): the list, one incident, the
 * prefill for one started from a host, group or alert, the Markdown
 * preview, and the writes. Every key starts with ['incidents', org], so
 * one invalidation refreshes them all. */

export interface IncidentFilter {
  pageId?: string;
  status?: 'open' | IncidentStatus;
}

/** What an incident is started from (plan 5B R8). */
export type IncidentSubject = { hostId: string } | { groupId: string } | { alertId: string };

function useInvalidate(org: string) {
  const qc = useQueryClient();
  return () => void qc.invalidateQueries({ queryKey: ['incidents', org] });
}

export function useIncidents(org: string, filter: IncidentFilter, enabled = true) {
  const query = { page_id: filter.pageId || undefined, status: filter.status || undefined };
  return useQuery({
    queryKey: ['incidents', org, 'list', query],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/incidents', { params: { path: { org }, query } })),
    enabled: !!org && enabled,
  });
}

export function useIncident(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['incidents', org, 'one', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/incidents/{id}', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
  });
}

/** fetchIncidentSuggestion asks which pages and components an incident
 * about subject would affect. */
export function fetchIncidentSuggestion(org: string, subject: IncidentSubject) {
  const query = 'hostId' in subject ? { host_id: subject.hostId } : 'groupId' in subject ? { group_id: subject.groupId } : { alert_id: subject.alertId };
  return unwrap(api.GET('/api/v1/orgs/{org}/incidents/suggest', { params: { path: { org }, query } }));
}

/** useIncidentPreview renders Markdown exactly as the status page will. */
export function useIncidentPreview(org: string) {
  return useMutation({
    mutationFn: (body: string) => unwrap(api.POST('/api/v1/orgs/{org}/incidents/preview', { params: { path: { org } }, body: { body } })),
  });
}

export function useCreateIncident(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (body: IncidentCreateInput) => unwrap(api.POST('/api/v1/orgs/{org}/incidents', { params: { path: { org } }, body })),
    onSuccess: invalidate,
  });
}

export function useUpdateIncident(org: string, id: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (body: IncidentSettingsInput) => unwrap(api.PUT('/api/v1/orgs/{org}/incidents/{id}', { params: { path: { org, id } }, body })),
    onSuccess: invalidate,
  });
}

export function useDeleteIncident(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/orgs/{org}/incidents/{id}', { params: { path: { org, id } } })),
    onSuccess: invalidate,
  });
}

/** useIncidentUpdateWrites posts, edits and deletes the updates of the
 * incident `id`. */
export function useIncidentUpdateWrites(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const path = { org, id };
  return {
    post: useMutation({
      mutationFn: (body: { status: IncidentStatus; body: string }) =>
        unwrap(api.POST('/api/v1/orgs/{org}/incidents/{id}/updates', { params: { path }, body })),
      onSuccess: invalidate,
    }),
    edit: useMutation({
      mutationFn: ({ updateId, body }: { updateId: string; body: string }) =>
        unwrap(api.PUT('/api/v1/orgs/{org}/incidents/{id}/updates/{updateId}', { params: { path: { ...path, updateId } }, body: { body } })),
      onSuccess: invalidate,
    }),
    remove: useMutation({
      mutationFn: (updateId: string) =>
        unwrap(api.DELETE('/api/v1/orgs/{org}/incidents/{id}/updates/{updateId}', { params: { path: { ...path, updateId } } })),
      onSuccess: invalidate,
    }),
  };
}
