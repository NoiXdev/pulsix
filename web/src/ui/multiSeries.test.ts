import { describe, expect, it } from 'vitest';
import { alignSeries, isolatedIndices, seriesStyle, SERIES_HUES } from './multiSeries.ts';

const at = (min: number) => new Date(Date.UTC(2026, 11, 2, 12, min)).toISOString();
const sec = (min: number) => Date.UTC(2026, 11, 2, 12, min) / 1000;

describe('alignSeries', () => {
  it('puts every series on the union of the bucket grid, null where an item has no bucket', () => {
    const data = alignSeries([
      { label: 'eth0', points: [{ at: at(0), value: 1 }, { at: at(2), value: 3 }] },
      { label: 'eth1', points: [{ at: at(1), value: 5 }, { at: at(2), value: 6 }] },
    ]);
    expect(data).toEqual([
      [sec(0), sec(1), sec(2)],
      [1, null, 3],
      [null, 5, 6],
    ]);
  });

  it('answers one empty x column for no series', () => {
    expect(alignSeries([])).toEqual([[]]);
  });
});

describe('seriesStyle', () => {
  it('derives a line’s style from its name alone, so it keeps it whatever else is shown', () => {
    expect(seriesStyle('eth0')).toEqual(seriesStyle('eth0'));
    const all = Array.from({ length: 200 }, (_, i) => seriesStyle(`item-${i}`));
    // Every one of the ten styles is reached: five hues, solid and dashed.
    const seen = new Set(all.map((s) => `${s.token}:${s.dash ? 'dashed' : 'solid'}`));
    expect(seen.size).toBe(10);
    for (const s of all) {
      const slot = Number(s.token.slice('--px-chart-'.length)) - 1;
      expect(s.fallback).toBe(SERIES_HUES[slot]);
      expect(s.dash === undefined || s.dash.join(' ') === '6 4').toBe(true);
    }
  });

  it('is stable for known names (pinned so a refactor cannot repaint every chart)', () => {
    expect(seriesStyle('eth0')).toEqual({ token: '--px-chart-3', fallback: SERIES_HUES[2], dash: undefined });
    expect(seriesStyle('eth1')).toEqual({ token: '--px-chart-2', fallback: SERIES_HUES[1], dash: undefined });
    expect(seriesStyle('/var')).toEqual({ token: '--px-chart-1', fallback: SERIES_HUES[0], dash: [6, 4] });
  });
});

describe('isolatedIndices', () => {
  it('names the values with no neighbour to draw a segment to', () => {
    expect(isolatedIndices([1, null, 3, null, null, 6, 7, null, 9])).toEqual([0, 2, 8]);
    expect(isolatedIndices([5])).toEqual([0]);
  });

  it('answers null when every value has a neighbour', () => {
    expect(isolatedIndices([1, 2, null, 4, 5])).toBeNull();
    expect(isolatedIndices([])).toBeNull();
  });
});
