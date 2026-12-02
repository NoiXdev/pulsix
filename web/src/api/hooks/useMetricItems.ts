import { useQuery } from '@tanstack/react-query';
import { api, unwrap } from '../client.ts';
import { errorStatus } from '../../lib/apiError.ts';
import type { MetricAggregate, MetricItemsMode, MetricRange } from '../types.ts';

/** What an open all-items chart shows (backlog 3.164). `agg` is only sent
 * in aggregate mode. */
export interface ItemsSelection {
  check: string;
  metric: string;
  range: MetricRange;
  mode: MetricItemsMode;
  agg: MetricAggregate;
}

/**
 * useHostMetricItems reads one metric across a check's items, bucketed
 * server-side, while a chart is open (`selection` null: nothing). Polled
 * and retried exactly like useHostMetric, for the same reasons: refetch
 * every 30 s while healthy, stop on a 4xx, never retry one fetch.
 */
export function useHostMetricItems(org: string, hostId: string, selection: ItemsSelection | null) {
  return useQuery({
    queryKey: ['host-metric-items', org, hostId, selection],
    queryFn: () => {
      const { check, metric, range, mode, agg } = selection!;
      return unwrap(
        api.GET('/api/v1/orgs/{org}/hosts/{id}/metrics/items', {
          params: { path: { org, id: hostId }, query: { check, metric, range, mode, ...(mode === 'aggregate' ? { agg } : {}) } },
        }),
      );
    },
    enabled: !!org && !!hostId && selection !== null,
    retry: false,
    refetchInterval: (query) => {
      const status = errorStatus(query.state.error);
      return status !== null && status >= 400 && status < 500 ? false : 30_000;
    },
  });
}
