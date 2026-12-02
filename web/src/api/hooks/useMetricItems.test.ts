import { describe, expect, it } from 'vitest';
import { itemsRefetchMs } from './useMetricItems.ts';

describe('itemsRefetchMs', () => {
  // An all-items read costs about one series per item, and a long range's
  // bucket is hours wide: it is refreshed less often the wider the window
  // (backlog 3.164 review).
  it.each([
    ['1h', 30_000],
    ['24h', 60_000],
    ['7d', 120_000],
    ['30d', 300_000],
    ['90d', 300_000],
  ] as const)('%s refreshes every %i ms', (range, ms) => {
    expect(itemsRefetchMs(range)).toBe(ms);
  });
});
