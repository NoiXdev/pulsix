import type { HostCheck, MetricAggregate, MetricItemSeries } from '../../api/types.ts';
import type { ChartSeries } from '../../ui/multiSeries.ts';
import { isGraphable, type MetricKinds } from './hostChecks.ts';

/** One metric of a check that gets an all-items chart (backlog 3.164). */
export interface AllItemsMetric {
  metric: string;
  /** How many named items report it on this check now. */
  items: number;
  /** The descriptors' default fold. */
  agg: MetricAggregate;
}

/**
 * allItemsMetrics lists the metrics of a check that get an "All items"
 * chart: numeric ones the descriptors give a default fold — so never a
 * count or a discrete metric — and that at least two named items report.
 * A whole-host value (item '') is not an item and never counts. Sorted by
 * metric name.
 */
export function allItemsMetrics(check: HostCheck, kinds: MetricKinds): AllItemsMetric[] {
  const items = new Map<string, Set<string>>();
  for (const v of check.values ?? []) {
    if (v.item === '' || v.vanished || !kinds.aggregates.has(v.metric) || !isGraphable(check, v, kinds)) continue;
    const set = items.get(v.metric) ?? new Set<string>();
    set.add(v.item);
    items.set(v.metric, set);
  }
  return [...items]
    .filter(([, set]) => set.size >= 2)
    .map(([metric, set]) => ({ metric, items: set.size, agg: kinds.aggregates.get(metric)! }))
    .sort((a, b) => a.metric.localeCompare(b.metric));
}

/**
 * overlaySeries turns the server's top items — ordered by peak — into the
 * chart's lines ordered by name, so the legend does not reshuffle when the
 * peaks do. Colours follow the item's name (seriesStyle), so an item keeps
 * its colour when the set of top items changes too.
 */
export function overlaySeries(series: readonly MetricItemSeries[]): ChartSeries[] {
  return [...series]
    .sort((a, b) => (a.item < b.item ? -1 : a.item > b.item ? 1 : 0))
    .map((s) => ({ label: s.item, points: s.points ?? [] }));
}
