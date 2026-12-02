/**
 * The all-items chart behind a check's "All items" entry (backlog 3.164):
 * one metric across the check's items, either each item as its own line
 * (the top ten by peak) or one line combined with sum, average, minimum or
 * maximum. The same range buttons as MetricGraphPanel, and the same lazy
 * chart shell.
 */
import { lazy, Suspense, type ReactNode } from 'react';
import { Button } from '../../ui/button.tsx';
import { Select } from '../../ui/Select.tsx';
import { ErrorBoundary } from '../../ui/ErrorBoundary.tsx';
import { useMonitoringSettings } from '../../api/hooks/useMonitoringSettings.ts';
import { useHostMetricItems, type ItemsSelection } from '../../api/hooks/useMetricItems.ts';
import type { MetricAggregate, MetricItemsMode } from '../../api/types.ts';
import { importMetricChart, importMultiSeriesChart } from './metricChartImport.ts';
import { activeRange, offeredRanges } from './graphRanges.ts';
import { overlaySeries } from './allItems.ts';
import { useT } from '../../i18n/useT.ts';

const MetricChart = lazy(() => importMetricChart().then((m) => ({ default: m.MetricChart })));
const MultiSeriesChart = lazy(() => importMultiSeriesChart().then((m) => ({ default: m.MultiSeriesChart })));

const CHART_HEIGHT = 180;
const MODES: MetricItemsMode[] = ['overlay', 'aggregate'];
const AGGS: MetricAggregate[] = ['sum', 'avg', 'min', 'max'];

export function MetricItemsPanel({
  org,
  hostId,
  selection,
  onChange,
}: {
  org: string;
  hostId: string;
  selection: ItemsSelection;
  onChange: (selection: ItemsSelection) => void;
}) {
  const t = useT();
  const a = t.hosts.allItems;
  const retention = useMonitoringSettings(org).data?.settings.retention_effective_days ?? 0;
  const ranges = offeredRanges(retention);
  const active: ItemsSelection = { ...selection, range: activeRange(selection.range, ranges) };
  const query = useHostMetricItems(org, hostId, active);
  const data = query.data;

  let chart: ReactNode = null;
  let note: string | null = null;
  if (data) {
    const series = data.series ?? [];
    if (active.mode === 'aggregate') {
      const label = a.aggregateLabel(active.check, active.metric, a.aggs[active.agg].toLowerCase(), data.total_items);
      chart = <MetricChart points={data.points ?? []} range={active.range} label={label} height={CHART_HEIGHT} />;
    } else {
      chart = <MultiSeriesChart series={overlaySeries(series)} range={active.range} label={a.overlayLabel(active.check, active.metric)} height={CHART_HEIGHT} />;
      if (data.total_items > series.length) note = a.more(series.length, data.total_items - series.length);
    }
  }

  return (
    <div className="rounded-md border border-border p-2">
      <div className="mb-2 flex flex-wrap items-center gap-1">
        {ranges.map((value) => (
          <Button
            key={value}
            type="button"
            variant={value === active.range ? 'primary' : 'ghost'}
            aria-pressed={value === active.range}
            onClick={() => onChange({ ...active, range: value })}
          >
            {t.hosts.graph.ranges[value]}
          </Button>
        ))}
        <div role="group" aria-label={a.modeLabel} className="ml-auto flex items-center gap-1">
          {MODES.map((mode) => (
            <Button
              key={mode}
              type="button"
              variant={mode === active.mode ? 'primary' : 'ghost'}
              aria-pressed={mode === active.mode}
              onClick={() => onChange({ ...active, mode })}
            >
              {a.modes[mode]}
            </Button>
          ))}
        </div>
        {active.mode === 'aggregate' && (
          <div className="w-36">
            <Select
              aria-label={a.aggLabel}
              options={AGGS.map((agg) => ({ value: agg, label: a.aggs[agg] }))}
              value={active.agg}
              onChange={(v) => onChange({ ...active, agg: v as MetricAggregate })}
            />
          </div>
        )}
      </div>
      {query.isError && (
        <p role="alert" className="text-xs text-destructive">
          {query.error instanceof Error ? query.error.message : t.hosts.graph.readFailed}
        </p>
      )}
      {!data && !query.isError && <p className="text-xs text-muted-foreground">{t.common.loading}</p>}
      {chart && (
        <ErrorBoundary
          resetKey={`${active.check}:${active.metric}:${active.range}:${active.mode}:${active.agg}`}
          fallback={
            <p role="alert" className="flex items-center justify-center text-xs text-muted-foreground" style={{ height: CHART_HEIGHT }}>
              {t.hosts.graph.chartFailed}
            </p>
          }
        >
          <Suspense
            fallback={
              <p className="flex items-center justify-center text-xs text-muted-foreground" style={{ height: CHART_HEIGHT }}>
                {t.common.loading}
              </p>
            }
          >
            {chart}
          </Suspense>
        </ErrorBoundary>
      )}
      {note && <p className="mt-1 text-[11px] text-muted-foreground">{note}</p>}
    </div>
  );
}
