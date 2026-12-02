import { LineChart } from 'lucide-react';
import { Button } from '../../ui/button.tsx';
import type { ItemsSelection } from '../../api/hooks/useMetricItems.ts';
import type { HostCheck } from '../../api/types.ts';
import { allItemsMetrics } from './allItems.ts';
import type { MetricKinds } from './hostChecks.ts';
import { MetricItemsPanel } from './MetricItemsPanel.tsx';
import { importMultiSeriesChart } from './metricChartImport.ts';
import { useT } from '../../i18n/useT.ts';

/**
 * HostCheckAllItems is the "All items" block under a check's values
 * (backlog 3.164): one row per metric that two or more of the check's
 * items report and that has an all-items chart (allItemsMetrics), each
 * opening MetricItemsPanel. Nothing renders for a check without one.
 */
export function HostCheckAllItems({
  org,
  hostId,
  check,
  kinds,
  open,
  onOpen,
}: {
  org: string;
  hostId: string;
  check: HostCheck;
  kinds: MetricKinds;
  open: ItemsSelection | null;
  onOpen: (selection: ItemsSelection | null) => void;
}) {
  const t = useT();
  const a = t.hosts.allItems;
  const metrics = allItemsMetrics(check, kinds);
  if (metrics.length === 0) return null;
  return (
    <section aria-label={a.heading} className="mt-3">
      <h4 className="mb-1 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">{a.heading}</h4>
      <ul className="flex flex-col gap-1.5">
        {metrics.map((m) => {
          const isOpen = open !== null && open.check === check.key && open.metric === m.metric;
          return (
            <li key={m.metric} className="flex flex-col gap-1.5">
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="min-w-40 text-muted-foreground">{a.entry(m.metric, m.items)}</span>
                <Button
                  type="button"
                  variant="ghost"
                  aria-label={a.openFor(check.key, m.metric)}
                  aria-expanded={isOpen}
                  onClick={() => {
                    // Warm the chunk beside the request, as the single graph does.
                    if (!isOpen) importMultiSeriesChart().catch(() => {});
                    onOpen(isOpen ? null : { check: check.key, metric: m.metric, range: '1h', mode: 'overlay', agg: m.agg });
                  }}
                >
                  <LineChart size={14} /> {a.open}
                </Button>
              </div>
              {isOpen && open && <MetricItemsPanel org={org} hostId={hostId} selection={open} onChange={onOpen} />}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
