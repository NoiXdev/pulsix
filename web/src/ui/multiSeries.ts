import type { MetricPoint } from '../api/types.ts';

/** One line of a MultiSeriesChart: its name and its bucketed points. */
export interface ChartSeries {
  label: string;
  points: MetricPoint[];
}

/** uPlot's aligned layout for several series: x in seconds, then one
 * column per series with null where that series has no bucket. */
export type AlignedSeries = [number[], ...(number | null)[][]];

/**
 * alignSeries puts every series on one x column — the union of their
 * timestamps. The server buckets them all on the same grid (backlog 3.164),
 * so the union is that grid with the buckets nobody reported left out; a
 * series missing a bucket gets null there, which uPlot draws as a gap.
 * Like toAlignedData, x is in seconds.
 */
export function alignSeries(series: ChartSeries[]): AlignedSeries {
  const xs = [...new Set(series.flatMap((s) => s.points.map((p) => Date.parse(p.at) / 1000)))].sort((a, b) => a - b);
  const index = new Map(xs.map((x, i) => [x, i]));
  const columns = series.map((s) => {
    const ys: (number | null)[] = new Array<number | null>(xs.length).fill(null);
    for (const p of s.points) ys[index.get(Date.parse(p.at) / 1000)!] = p.value;
    return ys;
  });
  return [xs, ...columns];
}

/**
 * The categorical hues, validated as a set for the dark surface (and with
 * a text legend beside them for the light one): cyan near the brand
 * accent, orange, violet, magenta, blue — none of them the state colours.
 * They are the fallbacks of `--px-chart-1…5` (globals.css), reached only
 * where the tokens cannot be resolved (jsdom).
 */
export const SERIES_HUES = ['#00A8C6', '#e76624', '#9887ef', '#e24d8b', '#338ced'] as const;

/** seriesStyle is the i-th line's colour token and dash: the five hues in
 * order, then the same five dashed, so ten lines stay apart without
 * inventing hues. */
export function seriesStyle(i: number): { token: string; fallback: string; dash: number[] | undefined } {
  const slot = i % SERIES_HUES.length;
  return {
    token: `--px-chart-${slot + 1}`,
    fallback: SERIES_HUES[slot],
    dash: i >= SERIES_HUES.length ? [6, 4] : undefined,
  };
}
