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

/** How often an open all-items chart refreshes, by range: the read costs
 * about one series per item, and a wide window's bucket is an hour or
 * more, so polling it every 30 s like the single graph would re-read
 * every item's 90 days twice a minute for a picture that barely moves. */
const REFETCH_MS: Record<MetricRange, number> = {
  '1h': 30_000,
  '24h': 60_000,
  '7d': 120_000,
  '30d': 300_000,
  '90d': 300_000,
};

export function itemsRefetchMs(range: MetricRange): number {
  return REFETCH_MS[range];
}

/**
 * useHostMetricItems reads one metric across a check's items, bucketed
 * server-side, while a chart is open (`selection` null: nothing). Retried
 * like useHostMetric — never within one fetch, and polling stops on a
 * 4xx — but polled by range (itemsRefetchMs).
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
      return status !== null && status >= 400 && status < 500 ? false : itemsRefetchMs(selection?.range ?? '1h');
    },
  });
}
