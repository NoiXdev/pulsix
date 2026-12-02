import { describe, expect, it } from 'vitest';
import { alignSeries, seriesStyle, SERIES_HUES } from './multiSeries.ts';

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
  it('walks the hues in order, then repeats them dashed', () => {
    expect(seriesStyle(0)).toEqual({ token: '--px-chart-1', fallback: SERIES_HUES[0], dash: undefined });
    expect(seriesStyle(4).token).toBe('--px-chart-5');
    expect(seriesStyle(5)).toEqual({ token: '--px-chart-1', fallback: SERIES_HUES[0], dash: [6, 4] });
    expect(seriesStyle(9).token).toBe('--px-chart-5');
  });
});
