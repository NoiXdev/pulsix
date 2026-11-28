import { useOpenAlertCount } from '../../api/hooks/useAlerts.ts';
import { may } from '../../lib/roles.ts';
import { useTabAttention } from './useTabAttention.ts';

/**
 * useOrgTabAttention marks the browser tab for the organization open in it
 * (backlog 2.148) and no other. The pending run request count — the one
 * the navigation already polls, passed in — shows only to a role that may
 * approve (jobs.run, the approve route's own permission, R1); the open
 * alert count is read only for a role that reads alerts (checks.read, R4).
 * Until the organization's role is known neither shows.
 */
export function useOrgTabAttention(org: string, role: string | undefined, enabled: boolean, pendingRunRequests: number | undefined) {
  const readsAlerts = may(role, 'checks.read');
  const openAlerts = useOpenAlertCount(org, { enabled: enabled && readsAlerts });
  useTabAttention({
    pendingRequests: may(role, 'jobs.run') ? pendingRunRequests : undefined,
    openAlerts: readsAlerts ? openAlerts : undefined,
  });
}
