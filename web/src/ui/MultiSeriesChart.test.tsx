import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import type uPlot from 'uplot';
import { MultiSeriesChart } from './MultiSeriesChart.tsx';
import type { ChartSeries } from './multiSeries.ts';
import { resizeTo } from '../test/resizeObserver.ts';

/** The real uPlot, wrapped so a test can see the instances a render built
 * (MetricChart.test.tsx's own pattern). */
const spy = vi.hoisted(() => ({ built: [] as uPlot[] }));
vi.mock('uplot', async (importOriginal) => {
  const actual = await importOriginal<{ default: typeof uPlot }>();
  const Wrapped = function (this: unknown, ...args: ConstructorParameters<typeof uPlot>) {
    const instance = new actual.default(...args);
    spy.built.push(instance);
    return instance;
  };
  return { ...actual, default: Wrapped };
});

beforeEach(() => {
  spy.built = [];
});

const start = Date.UTC(2026, 11, 2, 12, 0, 0);
function line(label: string, count: number): ChartSeries {
  return { label, points: Array.from({ length: count }, (_, i) => ({ at: new Date(start + i * 60_000).toISOString(), value: i })) };
}

describe('MultiSeriesChart', () => {
  it('draws one line per series and names each in the legend', () => {
    render(<MultiSeriesChart series={[line('eth0', 3), line('eth1', 2)]} range="1h" label="network net.rx_bytes_per_s" />);
    expect(screen.getByRole('img', { name: 'network net.rx_bytes_per_s over the last hour, 2 lines' })).toBeInTheDocument();
    expect(spy.built).toHaveLength(1);
    expect(spy.built[0].series.map((s) => s.label)).toEqual(['Time', 'eth0', 'eth1']);
    const legend = screen.getByRole('list', { name: 'Lines' });
    expect(legend).toHaveTextContent('eth0');
    expect(screen.getByRole('button', { name: 'eth1' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByText('No samples in this range.')).not.toBeInTheDocument();
  });

  it('toggles a line from the legend and keeps it hidden across a rebuild', () => {
    const { rerender } = render(<MultiSeriesChart series={[line('eth0', 3), line('eth1', 3)]} range="1h" label="rx" />);
    const eth1 = screen.getByRole('button', { name: 'eth1' });
    fireEvent.click(eth1);
    expect(eth1).toHaveAttribute('aria-pressed', 'false');
    expect(eth1).toHaveAttribute('title', 'Show eth1');
    expect(spy.built[0].series[2].show).toBe(false);

    // New points for the same lines feed the plot in place.
    rerender(<MultiSeriesChart series={[line('eth0', 4), line('eth1', 4)]} range="1h" label="rx" />);
    expect(spy.built).toHaveLength(1);
    expect(spy.built[0].data[0]).toHaveLength(4);

    // A different set of lines rebuilds it, with eth1 still hidden.
    rerender(<MultiSeriesChart series={[line('eth0', 4), line('eth1', 4), line('eth2', 4)]} range="1h" label="rx" />);
    expect(spy.built).toHaveLength(2);
    expect(spy.built[1].series[2].show).toBe(false);
    expect(spy.built[1].series[3].show).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'eth1' }));
    expect(spy.built[1].series[2].show).toBe(true);
  });

  it('says there is nothing to draw and leaves the legend out without series', () => {
    render(<MultiSeriesChart series={[]} range="7d" label="rx" />);
    expect(screen.getByText('No samples in this range.')).toBeInTheDocument();
    expect(screen.queryByRole('list')).not.toBeInTheDocument();
  });

  it('styles a line by its name, so it keeps its colour when the shown set changes', () => {
    const { rerender } = render(<MultiSeriesChart series={[line('/var', 2), line('eth0', 2)]} range="24h" label="rx" />);
    // seriesStyle pins /var to a dashed and eth0 to a solid style.
    expect(screen.getByRole('button', { name: '/var' }).querySelector('line')).toHaveAttribute('stroke-dasharray', '6 4');
    expect(screen.getByRole('button', { name: 'eth0' }).querySelector('line')).not.toHaveAttribute('stroke-dasharray');
    // uPlot wraps a stroke in a function; calling it yields the colour.
    const stroke = (plot: uPlot, i: number) => (plot.series[i].stroke as (u: uPlot, si: number) => string)(plot, i);
    const before = stroke(spy.built[0], 2);
    expect(before).toBe('#9887ef');

    rerender(<MultiSeriesChart series={[line('eth0', 2), line('eth9', 2)]} range="24h" label="rx" />);
    expect(spy.built).toHaveLength(2);
    expect(spy.built[1].series[1].label).toBe('eth0');
    expect(stroke(spy.built[1], 1)).toBe(before);
  });

  it('marks a lone bucket that has no neighbour to draw a line to', () => {
    // 50 buckets: past the marker threshold, so only isolated values get one.
    const dense = line('eth0', 50);
    const lone: ChartSeries = { label: 'eth1', points: [dense.points[49]] };
    render(<MultiSeriesChart series={[dense, lone]} range="24h" label="rx" />);
    const plot = spy.built[0];
    const filter = plot.series[2].points!.filter as (u: uPlot, si: number, show: boolean) => number[] | null;
    expect(filter(plot, 2, false)).toEqual([49]);
    expect(filter(plot, 1, false)).toBeNull();
    // While every point carries a marker, nothing is filtered.
    expect(filter(plot, 2, true)).toBeNull();
  });

  it('follows its container width', () => {
    const { container } = render(<MultiSeriesChart series={[line('eth0', 3)]} range="1h" label="rx" />);
    const host = container.querySelector('[role="img"]') as HTMLElement;
    act(() => resizeTo(host, 420));
    expect(spy.built[spy.built.length - 1].width).toBe(420);
  });
});
