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

/** The number of distinct line styles: every hue solid, then dashed. */
const STYLES = SERIES_HUES.length * 2;

/** nameHash is FNV-1a over the name's UTF-16 code units: small, stable
 * across sessions and browsers, and spread well enough for ten slots. */
function nameHash(name: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < name.length; i++) {
    h ^= name.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h;
}

/** seriesStyle is a line's colour token and dash, derived from its name
 * alone: an item keeps its colour whichever other items are shown, and in
 * every chart it appears in. Ten styles — the five hues solid, then
 * dashed — so two names may share one; the legend's text tells them apart. */
export function seriesStyle(name: string): { token: string; fallback: string; dash: number[] | undefined } {
  const style = nameHash(name) % STYLES;
  const slot = style % SERIES_HUES.length;
  return {
    token: `--px-chart-${slot + 1}`,
    fallback: SERIES_HUES[slot],
    dash: style >= SERIES_HUES.length ? [6, 4] : undefined,
  };
}

/** isolatedIndices lists the values with no neighbour on either side — a
 * bucket between gaps, an item that appeared in the last bucket. A line
 * needs two points, so without a marker such a value draws nothing at
 * all. Null when there is none. */
export function isolatedIndices(ys: ArrayLike<number | null | undefined>): number[] | null {
  const out: number[] = [];
  for (let i = 0; i < ys.length; i++) {
    if (ys[i] == null) continue;
    if ((i === 0 || ys[i - 1] == null) && (i === ys.length - 1 || ys[i + 1] == null)) out.push(i);
  }
  return out.length > 0 ? out : null;
}
