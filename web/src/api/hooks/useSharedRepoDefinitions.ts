import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { RepoDefinitionInput } from '../types.ts';

const queryKey = ['admin', 'repo-definitions'] as const;

/** The installation's own repository definitions (instance administrators
 * only; GET /admin/repos/definitions admits no other caller). Every
 * organization holds a projection of each one — this list is the
 * definitions themselves, not any organization's own repos. */
export function useRepoDefinitions() {
  return useQuery({ queryKey, queryFn: () => unwrap(api.GET('/api/v1/admin/repos/definitions')) });
}

export function useCreateRepoDefinition() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: RepoDefinitionInput) => unwrap(api.POST('/api/v1/admin/repos/definitions', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey }),
  });
}

export function useUpdateRepoDefinition(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: RepoDefinitionInput) =>
      unwrap(api.PUT('/api/v1/admin/repos/definitions/{id}', { params: { path: { id } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey }),
  });
}

/** Refused with ErrInUse (naming the organization and what still
 * references the projection) or a *NameCollisionError can never reach a
 * delete — only a create or rename collides on a name — so the only
 * failure a delete needs to surface here is "in use". */
export function useDeleteRepoDefinition() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/admin/repos/definitions/{id}', { params: { path: { id } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey }),
  });
}

/** What "Make shared" would do for an organization's own repository
 * (backlog 2.149): the definition it creates, how many organizations get a
 * projection, who blocks it by name, who has the same address. A refusal
 * (already shared, a credential in the URL) is this query's error. */
export function useSharePreview(orgId: string, repoId: string) {
  return useQuery({
    queryKey: ['admin', 'repo-share-preview', orgId, repoId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/admin/repos/definitions/share-preview', { params: { query: { org_id: orgId, repo_id: repoId } } })),
    retry: false,
    gcTime: 0,
  });
}

/** Makes an organization's own repository shared; the organization's
 * repository list (now marking it) and the definitions refresh. */
export function useShareRepo(org: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { org_id: string; repo_id: string }) =>
      unwrap(api.POST('/api/v1/admin/repos/definitions/share', { body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: ['repos', org] });
    },
  });
}

/** Every organization's projection of a shared repository with what uses
 * it, for "Make organization-only". */
export function useUnsharePreview(id: string) {
  return useQuery({
    queryKey: ['admin', 'repo-unshare-preview', id],
    queryFn: () => unwrap(api.GET('/api/v1/admin/repos/definitions/{id}/unshare-preview', { params: { path: { id } } })),
    retry: false,
    gcTime: 0,
  });
}

/** Gives a shared repository to one organization as its own; every
 * organization's repository list may change, so all of them refresh. */
export function useUnshareRepo(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (orgId: string) =>
      unwrap(api.POST('/api/v1/admin/repos/definitions/{id}/unshare', { params: { path: { id } }, body: { org_id: orgId } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: ['repos'] });
    },
  });
}
