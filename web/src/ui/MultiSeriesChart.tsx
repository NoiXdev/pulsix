import { useEffect, useRef, useState } from 'react';
import uPlot from 'uplot';
import 'uplot/dist/uPlot.min.css';
import type { MetricRange } from '../api/types.ts';
import { useT } from '../i18n/useT.ts';
import { alignSeries, isolatedIndices, seriesStyle, type ChartSeries } from './multiSeries.ts';

/** The same per-range tick formats as MetricChart's. */
const TICK_FORMAT: Record<MetricRange, string> = {
  '1h': '{HH}:{mm}',
  '24h': '{HH}:{mm}',
  '7d': '{DD}.{MM} {HH}h',
  '30d': '{DD}.{MM}',
  '90d': '{DD}.{MM}',
};

const FALLBACK = { border: '#1E2336', muted: '#6B7280' };

function token(name: string, fallback: string): string {
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value || fallback;
}

export interface MultiSeriesChartProps {
  /** The lines, in legend order. Each line's colour and dash follow its
   * label (seriesStyle), not its place in this list. */
  series: ChartSeries[];
  range: MetricRange;
  /** What is being plotted; part of the accessible name. */
  label: string;
  height?: number;
}

/**
 * MultiSeriesChart draws several series of one metric on one time axis
 * with uPlot (backlog 3.164's all-items overlay). Presentational like
 * MetricChart: it takes the series and knows nothing about hosts or checks.
 *
 * The legend is the chart's own HTML below the canvas — one toggle button
 * per line, named by its text and carrying its line's colour and dash as a
 * swatch — so a line is identified by words, not colour alone, and can be
 * hidden by keyboard. Hidden lines are remembered by name, so a refresh or
 * a rebuild does not bring them back.
 */
export function MultiSeriesChart({ series, range, label, height = 180 }: MultiSeriesChartProps) {
  const t = useT();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(0);
  const [hidden, setHidden] = useState<ReadonlySet<string>>(() => new Set());

  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    const measure = () => setWidth(el.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // As in MetricChart: the freshest data and hidden set, read by the
  // construction effect without rebuilding the plot whenever they change.
  const seriesRef = useRef(series);
  const hiddenRef = useRef(hidden);
  const plotRef = useRef<uPlot | null>(null);
  useEffect(() => {
    seriesRef.current = series;
    hiddenRef.current = hidden;
  });

  // The lines themselves are baked into uPlot's options, so a different set
  // of names is a rebuild; new points for the same names are a setData.
  const names = series.map((s) => s.label).join('\u0000');

  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    const axisColor = token('--px-border', FALLBACK.border);
    const tickColor = token('--px-muted', FALLBACK.muted);
    const current = seriesRef.current;
    const plot = new uPlot(
      {
        width: width || 600,
        height,
        legend: { show: false },
        scales: { x: { time: true } },
        axes: [
          { stroke: tickColor, grid: { stroke: axisColor, width: 1 }, ticks: { stroke: axisColor }, values: TICK_FORMAT[range] },
          { stroke: tickColor, grid: { stroke: axisColor, width: 1 }, ticks: { stroke: axisColor }, size: 48 },
        ],
        series: [
          {},
          ...current.map((s) => {
            const style = seriesStyle(s.label);
            return {
              label: s.label,
              stroke: token(style.token, style.fallback),
              dash: style.dash,
              width: 1.5,
              show: !hiddenRef.current.has(s.label),
              // Markers on every point while the grid is sparse; past that
              // only on a value with no neighbour, which a line cannot draw.
              points: {
                show: (u: uPlot) => u.data[0].length < 40,
                filter: (u: uPlot, si: number, show: boolean) => (show ? null : isolatedIndices(u.data[si])),
              },
            };
          }),
        ],
      },
      alignSeries(current) as uPlot.AlignedData,
      el,
    );
    plotRef.current = plot;
    return () => {
      plotRef.current = null;
      plot.destroy();
    };
  }, [range, label, height, width, names]);

  useEffect(() => {
    plotRef.current?.setData(alignSeries(series) as uPlot.AlignedData);
  }, [series]);

  const toggle = (name: string, index: number) => {
    const show = hidden.has(name);
    const next = new Set(hidden);
    if (show) next.delete(name);
    else next.add(name);
    setHidden(next);
    plotRef.current?.setSeries(index + 1, { show });
  };

  const empty = series.every((s) => s.points.length === 0);

  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <div ref={hostRef} role="img" aria-label={t.ui.chart.multiLabel(label, t.ui.chart.ranges[range], series.length)} style={{ height }} />
        {empty && (
          <span className="pointer-events-none absolute inset-0 flex items-center justify-center text-xs text-muted-foreground">
            {t.ui.chart.empty}
          </span>
        )}
      </div>
      {series.length > 0 && (
        <ul aria-label={t.ui.chart.legend} className="flex flex-wrap gap-1">
          {series.map((s, i) => {
            const style = seriesStyle(s.label);
            const shown = !hidden.has(s.label);
            return (
              <li key={s.label}>
                <button
                  type="button"
                  aria-pressed={shown}
                  title={t.ui.chart.toggle(s.label, shown)}
                  onClick={() => toggle(s.label, i)}
                  className={`inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 text-[11px] hover:bg-accent focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary ${shown ? 'text-foreground' : 'text-muted-foreground line-through'}`}
                >
                  <svg width="16" height="6" aria-hidden className={shown ? undefined : 'opacity-40'}>
                    <line
                      x1="0"
                      y1="3"
                      x2="16"
                      y2="3"
                      strokeWidth="2"
                      style={{ stroke: `var(${style.token}, ${style.fallback})` }}
                      strokeDasharray={style.dash?.join(' ')}
                    />
                  </svg>
                  <span className="font-mono">{s.label}</span>
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
