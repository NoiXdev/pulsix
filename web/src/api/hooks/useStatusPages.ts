import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { StatusAppearanceInput, StatusComponentInput, StatusPageInput } from '../types.ts';

/** Status pages (plan 5A-1): pages, sections, components, the state
 * preview and the host and group cards. Every key starts with
 * ['status-pages', org], so one invalidation refreshes them all. */

function useInvalidate(org: string) {
  const qc = useQueryClient();
  return () => void qc.invalidateQueries({ queryKey: ['status-pages', org] });
}

export function useStatusPages(org: string, enabled = true) {
  return useQuery({
    queryKey: ['status-pages', org, 'list'],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages', { params: { path: { org } } })),
    enabled: !!org && enabled,
  });
}

export function useStatusPage(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['status-pages', org, 'page', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
  });
}

export function useStatusSections(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['status-pages', org, 'sections', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/sections', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
  });
}

export function useStatusComponents(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['status-pages', org, 'components', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/components', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
  });
}

/** useStatusComponentsOfPages reads the components of several pages at
 * once (the incident dialog lists those of the pages it publishes on). */
export function useStatusComponentsOfPages(org: string, ids: string[]) {
  return useQueries({
    queries: ids.map((id) => ({
      queryKey: ['status-pages', org, 'components', id],
      queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/components', { params: { path: { org, id } } })),
      enabled: !!org,
    })),
  });
}

/** useStatusPreview is what the page would show now, refreshed every 30 s
 * (the public page's own cache time). */
export function useStatusPreview(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['status-pages', org, 'preview', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/preview', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
    refetchInterval: 30_000,
  });
}

/** useStatusPlacements lists the components on one host (its own and its
 * checks') or one monitoring group. */
export function useStatusPlacements(org: string, target: { hostId: string } | { groupId: string }, enabled = true) {
  const query = 'hostId' in target ? { host_id: target.hostId } : { group_id: target.groupId };
  return useQuery({
    queryKey: ['status-pages', org, 'placements', query],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-components', { params: { path: { org }, query } })),
    enabled: !!org && enabled,
  });
}

export function useCreateStatusPage(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (body: { name: string; slug: string; language?: string; timezone?: string }) =>
      unwrap(api.POST('/api/v1/orgs/{org}/status-pages', { params: { path: { org } }, body })),
    onSuccess: invalidate,
  });
}

export function useUpdateStatusPage(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: StatusPageInput) => unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}', { params: { path: { org, id } }, body })),
    onSuccess: () => {
      invalidate();
      // The maintenance list names the pages windows are announced on
      // (plan 5A-3, fix round 1 R19).
      void qc.invalidateQueries({ queryKey: ['maintenance-windows', org] });
    },
  });
}

export function useDeleteStatusPage(org: string) {
  const invalidate = useInvalidate(org);
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}', { params: { path: { org, id } } })),
    onSuccess: () => {
      invalidate();
      // The page's maintenance announcements went with it (plan 5A-3 R7),
      // and its incidents lost it (plan 5B R6).
      void qc.invalidateQueries({ queryKey: ['maintenance-windows', org] });
      void qc.invalidateQueries({ queryKey: ['incidents', org] });
    },
  });
}

/** useStatusSectionWrites adds, renames, deletes and reorders a page's
 * sections. */
export function useStatusSectionWrites(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const path = { org, id };
  return {
    create: useMutation({
      mutationFn: (title: string) => unwrap(api.POST('/api/v1/orgs/{org}/status-pages/{id}/sections', { params: { path }, body: { title } })),
      onSuccess: invalidate,
    }),
    rename: useMutation({
      mutationFn: ({ sectionId, title }: { sectionId: string; title: string }) =>
        unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/sections/{sectionId}', { params: { path: { ...path, sectionId } }, body: { title } })),
      onSuccess: invalidate,
    }),
    remove: useMutation({
      mutationFn: (sectionId: string) =>
        unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}/sections/{sectionId}', { params: { path: { ...path, sectionId } } })),
      onSuccess: invalidate,
    }),
    reorder: useMutation({
      mutationFn: (ids: string[]) => unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/sections/order', { params: { path }, body: { ids } })),
      onSuccess: invalidate,
    }),
  };
}

/** useStatusComponentWrites adds, changes, removes and reorders the
 * components of the page `id`. */
export function useStatusComponentWrites(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const path = { org, id };
  return {
    create: useMutation({
      mutationFn: (body: StatusComponentInput) => unwrap(api.POST('/api/v1/orgs/{org}/status-pages/{id}/components', { params: { path }, body })),
      onSuccess: invalidate,
    }),
    update: useMutation({
      mutationFn: ({ componentId, body }: { componentId: string; body: StatusComponentInput }) =>
        unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/components/{componentId}', { params: { path: { ...path, componentId } }, body })),
      onSuccess: invalidate,
    }),
    remove: useMutation({
      mutationFn: (componentId: string) =>
        unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}/components/{componentId}', { params: { path: { ...path, componentId } } })),
      onSuccess: invalidate,
    }),
    reorder: useMutation({
      mutationFn: (ids: string[]) => unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/components/order', { params: { path }, body: { ids } })),
      onSuccess: invalidate,
    }),
  };
}

/** useRemoveStatusComponent removes a component from whichever page it is
 * on (the host and group cards list components of several pages). */
export function useRemoveStatusComponent(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: ({ pageId, componentId }: { pageId: string; componentId: string }) =>
      unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}/components/{componentId}', { params: { path: { org, id: pageId, componentId } } })),
    onSuccess: invalidate,
  });
}

/** useAddStatusComponent adds a component to a page the caller picks (the
 * host and group cards' "Show on status page…"). */
export function useAddStatusComponent(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: ({ pageId, body }: { pageId: string; body: StatusComponentInput }) =>
      unwrap(api.POST('/api/v1/orgs/{org}/status-pages/{id}/components', { params: { path: { org, id: pageId } }, body })),
    onSuccess: invalidate,
  });
}

/** useStatusLogo reads a page's stored logo (plan 5C-1 R11) for the
 * editor's preview; keyed on its hash, so a new logo is fetched anew. */
export function useStatusLogo(org: string, id: string, hash: string) {
  return useQuery({
    queryKey: ['status-pages', org, 'logo', id, hash],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/logo', { params: { path: { org, id } } })),
    enabled: !!org && !!id && !!hash,
    staleTime: Infinity,
  });
}

/** useStatusAppearanceWrites sets a page's appearance and uploads or
 * removes its logo (plan 5C-1 R11). */
export function useStatusAppearanceWrites(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const path = { org, id };
  return {
    update: useMutation({
      mutationFn: (body: StatusAppearanceInput) => unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/appearance', { params: { path }, body })),
      onSuccess: invalidate,
    }),
    setLogo: useMutation({
      mutationFn: (data: string) => unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/logo', { params: { path }, body: { data } })),
      onSuccess: invalidate,
    }),
    removeLogo: useMutation({
      mutationFn: () => unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}/logo', { params: { path } })),
      onSuccess: invalidate,
    }),
  };
}

/** useStatusDomain reads a page's custom domain and the host its DNS
 * record points at (plan 5C-2 R14). */
export function useStatusDomain(org: string, id: string) {
  return useQuery({
    queryKey: ['status-pages', org, 'domain', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/domain', { params: { path: { org, id } } })),
    enabled: !!org && !!id,
  });
}

/** useStatusDomainWrites sets, removes and verifies a page's custom
 * domain (plan 5C-2 R14). */
export function useStatusDomainWrites(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const path = { org, id };
  return {
    set: useMutation({
      mutationFn: (domain: string) => unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/domain', { params: { path }, body: { domain } })),
      onSuccess: invalidate,
    }),
    remove: useMutation({
      mutationFn: () => unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}/domain', { params: { path } })),
      onSuccess: invalidate,
    }),
    verify: useMutation({
      mutationFn: () => unwrap(api.POST('/api/v1/orgs/{org}/status-pages/{id}/domain/verify', { params: { path } })),
      onSuccess: invalidate,
    }),
  };
}

/** useStatusSubscriptions reads a page's visitor e-mail subscriptions:
 * the switch, the privacy link, whether the installation can send them,
 * and the counts (plan 5C-3 R14). */
export function useStatusSubscriptions(org: string, id: string) {
  return useQuery({
    queryKey: ['status-pages', org, 'subscriptions', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/subscriptions', { params: { path: { org, id } } })),
    enabled: !!org && !!id,
  });
}

/** useStatusSubscribers lists a page's subscribers, for operators and
 * above only (plan 5C-3 R14). */
export function useStatusSubscribers(org: string, id: string, enabled: boolean) {
  return useQuery({
    queryKey: ['status-pages', org, 'subscribers', id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/status-pages/{id}/subscribers', { params: { path: { org, id } } })),
    enabled: enabled && !!org && !!id,
  });
}

/** useStatusSubscriptionWrites sets the switch and privacy link and
 * removes a subscriber (plan 5C-3 R14). */
export function useStatusSubscriptionWrites(org: string, id: string) {
  const invalidate = useInvalidate(org);
  const path = { org, id };
  return {
    set: useMutation({
      mutationFn: (body: { enabled: boolean; privacy_url: string }) =>
        unwrap(api.PUT('/api/v1/orgs/{org}/status-pages/{id}/subscriptions', { params: { path }, body })),
      onSuccess: invalidate,
    }),
    remove: useMutation({
      mutationFn: (subscriber: string) =>
        unwrap(api.DELETE('/api/v1/orgs/{org}/status-pages/{id}/subscribers/{subscriber}', { params: { path: { ...path, subscriber } } })),
      onSuccess: invalidate,
    }),
  };
}
