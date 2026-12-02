import { describe, expect, it } from 'vitest';
import type { HostCheck, HostCheckValue } from '../../api/types.ts';
import { CHECK_PLUGINS } from '../../test/checkPlugins.ts';
import { allItemsMetrics, overlaySeries } from './allItems.ts';
import { metricKinds } from './hostChecks.ts';

const kinds = metricKinds(CHECK_PLUGINS);

const value = (item: string, metric: string, over: Partial<HostCheckValue> = {}): HostCheckValue => ({
  item, metric, at: '2026-12-02T12:00:00Z', stale: false, state: null, flapping: false, state_stale: false, ignored: false, vanished: false, value: 1, ...over,
});

const check = (plugin: HostCheck['plugin'], values: HostCheckValue[]): HostCheck => ({
  definition_id: 'd1', key: plugin, plugin, params: {}, interval_seconds: 60, enabled: true, origin: 'seed', source: 'org', values,
});

describe('metricKinds aggregates', () => {
  it('reads each metric’s default fold off the descriptors', () => {
    expect(kinds.aggregates.get('net.rx_bytes_per_s')).toBe('sum');
    expect(kinds.aggregates.get('disk.used_pct')).toBe('max');
    expect(kinds.aggregates.get('docker.cpu_percent')).toBe('avg');
    expect(kinds.aggregates.get('smart.nvme_available_spare_pct')).toBe('min');
    // none is the descriptors' way of saying "no all-items chart".
    expect(kinds.aggregates.has('temp.high_celsius')).toBe(false);
    expect(kinds.aggregates.get('temp.celsius')).toBe('max');
    expect(kinds.aggregates.has('docker.restart_count')).toBe(false);
    expect(kinds.aggregates.has('docker.state')).toBe(false);
  });
});

describe('allItemsMetrics', () => {
  it('offers a numeric metric with a default that two or more items report', () => {
    const got = allItemsMetrics(
      check('network', [
        value('eth0', 'net.tx_bytes_per_s'), value('eth1', 'net.tx_bytes_per_s'),
        value('eth0', 'net.rx_bytes_per_s'), value('eth1', 'net.rx_bytes_per_s'), value('eth2', 'net.rx_bytes_per_s', { value: undefined, error: 'e' }),
      ]),
      kinds,
    );
    expect(got).toEqual([
      { metric: 'net.rx_bytes_per_s', items: 3, agg: 'sum' },
      { metric: 'net.tx_bytes_per_s', items: 2, agg: 'sum' },
    ]);
  });

  it('never offers one item, whole-host values, counts, discrete or vanished ones', () => {
    expect(allItemsMetrics(check('disk', [value('/', 'disk.used_pct'), value('', 'disk.used_pct')]), kinds)).toEqual([]);
    expect(allItemsMetrics(check('cpu', [value('', 'cpu.used_pct')]), kinds)).toEqual([]);
    expect(
      allItemsMetrics(
        check('docker', [
          value('web', 'docker.restart_count'), value('db', 'docker.restart_count'),
          value('web', 'docker.state', { value: undefined, label: 'running' }), value('db', 'docker.state', { value: undefined, label: 'running' }),
        ]),
        kinds,
      ),
    ).toEqual([]);
    expect(allItemsMetrics(check('disk', [value('/', 'disk.used_pct'), value('/var', 'disk.used_pct', { vanished: true })]), kinds)).toEqual([]);
  });
});

describe('overlaySeries', () => {
  it('orders the lines by item name so colours follow the item, not its peak', () => {
    const got = overlaySeries([
      { item: 'eth2', peak: 9, points: [{ at: '2026-12-02T12:00:00Z', value: 9 }] },
      { item: 'eth0', peak: 5, points: null as never },
    ]);
    expect(got).toEqual([
      { label: 'eth0', points: [] },
      { label: 'eth2', points: [{ at: '2026-12-02T12:00:00Z', value: 9 }] },
    ]);
  });
});
