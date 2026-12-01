import { useQuery } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';

/** useAssistantTools reads the assistant tool catalogue (backlog 2.153,
 * GET /orgs/{org}/assistant/tools, org.settings.read — every member): every
 * tool the assistant endpoint has, generated from its own tool list, each
 * marked whether the member's role covers it, plus the organization's
 * assistant switch and the endpoint paths. */
export function useAssistantTools(org: string, opts: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: ['assistant-tools', org],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/assistant/tools', { params: { path: { org } } })),
    enabled: !!org && (opts.enabled ?? true),
  });
}
