import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import { ifMatch } from '../ifMatch.ts';
import type { TemplateInput } from '../types.ts';

function useInvalidate(org: string) {
  const qc = useQueryClient();
  return () => {
    void qc.invalidateQueries({ queryKey: ['templates', org] });
    void qc.invalidateQueries({ queryKey: ['jobs', org] });
  };
}

export function useTemplates(org: string) {
  return useQuery({
    queryKey: ['templates', org],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/job-templates', { params: { path: { org } } })),
    enabled: !!org,
  });
}

export function useTemplate(org: string, id: string) {
  return useQuery({
    queryKey: ['templates', org, id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/job-templates/{id}', { params: { path: { org, id } } })),
    enabled: !!org && !!id,
  });
}

export function useCreateTemplate(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (body: TemplateInput) => unwrap(api.POST('/api/v1/orgs/{org}/job-templates', { params: { path: { org } }, body })),
    onSuccess: invalidate,
  });
}

/** useUpdateTemplate saves a template's settings under If-Match (its
 * revision, quoted like the ETag): a stale one answers 412, an ApiError
 * with that status — an automatic variables sync moves the revision too.
 * The saved template the response carries goes into the template's own
 * query at once, so a page showing it never shows the values it had
 * before the save while the read again is under way. */
export function useUpdateTemplate(org: string, id: string) {
  const qc = useQueryClient();
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: ({ body, revision }: { body: TemplateInput; revision: number }) =>
      unwrap(api.PUT('/api/v1/orgs/{org}/job-templates/{id}', { params: { path: { org, id }, header: ifMatch(revision) }, body })),
    onSuccess: (saved) => {
      qc.setQueryData(['templates', org, id], saved);
      invalidate();
    },
  });
}

export function useDeleteTemplate(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/orgs/{org}/job-templates/{id}', { params: { path: { org, id } } })),
    onSuccess: invalidate,
  });
}

/** fetchTemplateEnrollment reads what a run of the template started now
 * enrols the agent on (spec 2026-11-25 B): the person confirms it before
 * the start, which sends the hosts' ids back as `enrollHostIds`. */
export function fetchTemplateEnrollment(org: string, id: string, hostId?: string) {
  return unwrap(
    api.GET('/api/v1/orgs/{org}/job-templates/{id}/enrollment-preview', {
      params: { path: { org, id }, query: hostId ? { host_id: hostId } : {} },
    }),
  );
}

/** useTemplateEnrollment is fetchTemplateEnrollment as a query, read
 * fresh each time a run start opens (never from a cache: a template
 * switched to enrolling since must still be confirmed). */
export function useTemplateEnrollment(org: string, id: string, hostId?: string) {
  return useQuery({
    queryKey: ['template-enrollment', org, id, hostId ?? ''],
    queryFn: () => fetchTemplateEnrollment(org, id, hostId),
    enabled: !!org && !!id,
    gcTime: 0,
    staleTime: 0,
  });
}

/** useRunTemplateById starts a template's run (202, { jobs: [...] }, one
 * per involved zone sharing a run group) so the SPA can navigate to the run
 * view. With `hostId` the run is narrowed to that one host; the field is
 * left out of the body when unset, because the server refuses an empty
 * `host_id`. `followUps` replaces the template's own follow-ups for this
 * run (an empty list starts none); left undefined, the template's list
 * applies and the field is not sent. */
export function useRunTemplateById(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, hostId, followUps, enrollHostIds }: { id: string; hostId?: string; followUps?: string[]; enrollHostIds?: string[] }) =>
      unwrap(
        api.POST('/api/v1/orgs/{org}/job-templates/{id}/run', {
          params: { path: { org, id } },
          body:
            hostId || followUps || enrollHostIds
              ? { host_id: hostId, follow_ups: followUps, enroll_host_ids: enrollHostIds }
              : undefined,
        }),
      ),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['jobs', org] }),
  });
}

/** useDryRunTemplateById starts a template's dry run (backlog 2.150) on
 * its own route: check mode, diffs on, no follow-ups, no agents; with
 * `hostId` narrowed to that one host. 202 with the run's jobs. */
export function useDryRunTemplateById(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, hostId }: { id: string; hostId?: string }) =>
      unwrap(
        api.POST('/api/v1/orgs/{org}/job-templates/{id}/dry-run', {
          params: { path: { org, id } },
          body: hostId ? { host_id: hostId } : undefined,
        }),
      ),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['jobs', org] }),
  });
}
