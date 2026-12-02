import type { MetricRange } from '../../api/types.ts';

const RANGES: MetricRange[] = ['1h', '24h', '7d'];

/** The longer ranges (backlog 3.15) and the days of retention each needs:
 * a window beyond what the organization keeps would only show empty space. */
const LONG_RANGES: Array<[MetricRange, number]> = [
  ['30d', 30],
  ['90d', 90],
];

/** offeredRanges is what a graph offers under the organization's effective
 * retention (0 while it loads or if the read failed: the short ranges). */
export function offeredRanges(retentionDays: number): MetricRange[] {
  return [...RANGES, ...LONG_RANGES.filter(([, days]) => retentionDays >= days).map(([range]) => range)];
}

/** activeRange is range when it is offered, else 7 d: a long range stops
 * being offered when the retention falls below it, and the graph then
 * shows (and asks for) a window a button names. */
export function activeRange(range: MetricRange, offered: readonly MetricRange[]): MetricRange {
  return offered.includes(range) ? range : '7d';
}
