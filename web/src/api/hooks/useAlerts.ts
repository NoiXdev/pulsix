import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import type { AlertAcknowledgeInput, AlertSnoozeInput } from '../types.ts';
import type { ServerPageQuery } from './paging.ts';

/**
 * AlertFilter mirrors GET /orgs/{org}/alerts' own query parameters
 * (alert_handlers.go's alertListInput): every field narrows, none widens,
 * and the zero filter matches every alert in the organization — the same
 * "undefined means not set" convention useFleet.ts's FleetFilter uses for
 * its own query. `host` exists on the route for the host page's own
 * filtered view (v0.4a design, "the host view is a filter on this list,
 * not its own endpoint"); the Alerts page shows it as a removable pill
 * when HostAlertsCard's link sets it, but offers no picker for it.
 */
export interface AlertFilter {
  state?: 'open' | 'closed';
  severity?: 'warn' | 'crit' | 'unknown';
  host?: string;
  /** Backlog 3.133a: one cluster's alerts, its nodes' member alerts
   * included — the cluster page's own view. */
  cluster?: string;
  scope?: 'tuple' | 'host';
  acknowledged?: boolean;
  muted?: boolean;
}

/** Alerts fetched per page. The API defaults to 20 and clamps at 100
 * (internal/alerts MaxListLimit); asking explicitly keeps the page size a
 * decision made here rather than an accident of the server default — the
 * same reasoning HOSTS_PAGE_SIZE already carries. */
export const ALERTS_PAGE_SIZE = 50;

/** useInvalidate refreshes BOTH keys an alert mutation can affect: the
 * list (['alerts', org, filter]) and one alert's own detail
 * (['alert', org, id]), which the timeline is read from. Targeting only
 * the list was harmless while nothing rendered a timeline beside a write
 * — HostAlertsCard offers no row actions — but AlertsPage now discloses
 * the timeline right next to Acknowledge and Snooze, so an acknowledgement
 * would have left the open timeline below it still showing the state
 * before it (review finding, Minor 10). */
function useInvalidate(org: string) {
  const qc = useQueryClient();
  return () => {
    void qc.invalidateQueries({ queryKey: ['alerts', org] });
    void qc.invalidateQueries({ queryKey: ['alert', org] });
  };
}

/**
 * useAlerts reads the organization's alerts matching `filter`, newest
 * opened first (the server's own order — this page does not re-sort, the
 * same discipline FleetPage already holds), one page per request,
 * following the API's `next_cursor` through `fetchNextPage`.
 *
 * Paginated because the alerts table has no retention policy by design
 * (an alert must outlive check_state_changes' 90 days), so an unpaginated
 * list grew without limit and the page's own default filter asks for
 * every state (review finding, Important). The shape is useHosts' own,
 * down to the page size constant.
 *
 * `next_cursor` is the only thing that says whether another page exists:
 * the server applies the `muted` filter after cutting the page, so a page
 * can come back shorter than ALERTS_PAGE_SIZE — even empty — with more
 * still to come. getNextPageParam therefore reads the cursor and never
 * the row count.
 */
export function useAlerts(org: string, filter: AlertFilter = {}, enabled = true) {
  return useInfiniteQuery({
    queryKey: ['alerts', org, filter],
    initialPageParam: '',
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET('/api/v1/orgs/{org}/alerts', {
          params: {
            path: { org },
            query: {
              state: filter.state ?? '',
              severity: filter.severity ?? '',
              host: filter.host ?? '',
              cluster: filter.cluster ?? '',
              scope: filter.scope ?? '',
              acknowledged: filter.acknowledged === undefined ? '' : String(filter.acknowledged),
              muted: filter.muted === undefined ? '' : String(filter.muted),
              cursor: pageParam || undefined,
              limit: ALERTS_PAGE_SIZE,
            },
          },
        }),
      ),
    getNextPageParam: (lastPage) => lastPage.next_cursor || undefined,
    enabled: !!org && enabled,
  });
}

type AlertSort = 'opened' | 'host' | 'peak' | 'tracked' | 'acknowledged';

/**
 * useAlertsPage is the alerts list one numbered page at a time (the API's
 * page mode, which also answers the total — with the `muted` filter
 * already applied to it, so the total is right). The previous page stays on
 * screen while the next one loads. The key keeps the ['alerts', org] prefix
 * every alert mutation invalidates. `enabled` waits for the list's
 * preferences (useListView's `ready`) and for the caller's permission.
 */
export function useAlertsPage(org: string, filter: AlertFilter, page: ServerPageQuery, opts: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: ['alerts', org, 'page', filter, page],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{org}/alerts', {
          params: {
            path: { org },
            query: {
              state: filter.state,
              severity: filter.severity,
              host: filter.host || undefined,
              scope: filter.scope,
              acknowledged: filter.acknowledged === undefined ? undefined : String(filter.acknowledged),
              muted: filter.muted === undefined ? undefined : String(filter.muted),
              page: page.page,
              per_page: page.per_page,
              sort: page.sort as AlertSort | undefined,
              order: page.order,
            },
          },
        }),
      ),
    placeholderData: keepPreviousData,
    enabled: !!org && (opts.enabled ?? true),
  });
}

/** How often the browser tab's open alert count is refreshed: the pending
 * run request count's cadence (backlog 2.148). */
export const OPEN_ALERT_POLL_MS = 30_000;

/**
 * useOpenAlertCount is the number of alerts that still need someone (backlog
 * 2.148, R2): open, not acknowledged and not muted, any severity — the
 * Alerts page with those three filters. It reads the list in page mode,
 * where the muted filter runs in the query and `total` is exact, at the
 * smallest page size; no count route of its own (R3). A response without a
 * total (a manager without page mode) counts as nothing open. Under the
 * ['alerts', org] key, so an acknowledgement or snooze refreshes it at once.
 */
export function useOpenAlertCount(org: string, opts: { enabled?: boolean } = {}) {
  const query = useQuery({
    queryKey: ['alerts', org, 'open-count'],
    queryFn: async () => {
      const res = await unwrap(
        api.GET('/api/v1/orgs/{org}/alerts', {
          params: { path: { org }, query: { state: 'open', acknowledged: 'false', muted: 'false', page: 1, per_page: 10 } },
        }),
      );
      return res.total ?? 0;
    },
    enabled: !!org && (opts.enabled ?? true),
    refetchInterval: OPEN_ALERT_POLL_MS,
  });
  return query.data;
}

/**
 * useAlert reads one alert with its timeline (v0.4a design, "GUI" — "the
 * full story of one alert"): GET /alerts/{id}, not a second list request
 * filtered to one id — the detail route is the one place the timeline
 * comes from at all.
 */
export function useAlert(org: string, id: string, enabled = true) {
  return useQuery({
    queryKey: ['alert', org, id],
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org}/alerts/{id}', { params: { path: { org, id } } })),
    enabled: !!org && !!id && enabled,
  });
}

/** useAcknowledgeAlert records that the caller knows about an alert — never
 * a mute (Suppression is untouched, design doc's own "acknowledging is not
 * muting"). */
export function useAcknowledgeAlert(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: AlertAcknowledgeInput }) =>
      unwrap(api.POST('/api/v1/orgs/{org}/alerts/{id}/acknowledge', { params: { path: { org, id } }, body })),
    onSuccess: invalidate,
  });
}

export function useUnacknowledgeAlert(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/orgs/{org}/alerts/{id}/acknowledge', { params: { path: { org, id } } })),
    onSuccess: invalidate,
  });
}

/** useSnoozeAlert mutes one alert until an instant or until its severity
 * next changes — Service.Snooze's own "never both, never neither" is
 * enforced there; SnoozeDialog enforces it again client-side so Save never
 * sends a combination the server would 422 on. */
export function useSnoozeAlert(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: AlertSnoozeInput }) =>
      unwrap(api.POST('/api/v1/orgs/{org}/alerts/{id}/snooze', { params: { path: { org, id } }, body })),
    onSuccess: invalidate,
  });
}

export function useUnsnoozeAlert(org: string) {
  const invalidate = useInvalidate(org);
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/v1/orgs/{org}/alerts/{id}/snooze', { params: { path: { org, id } } })),
    onSuccess: invalidate,
  });
}
