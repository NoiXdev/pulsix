import { describe, expect, it } from 'vitest';
import { LOSS_SHOWN_DAYS, recentCheckLoss } from './agentDrops.ts';

describe('recentCheckLoss', () => {
  const now = new Date('2026-11-28T12:00:00Z');
  const loss = (newest: string) => ({ count: 3, oldest: '2026-10-01T00:00:00Z', newest });

  it('names none for an agent without a loss', () => {
    expect(recentCheckLoss(undefined, now)).toBeNull();
  });

  it(`names a loss until its newest sample is ${LOSS_SHOWN_DAYS} days old`, () => {
    expect(recentCheckLoss(loss('2026-11-28T11:00:00Z'), now)).not.toBeNull();
    expect(recentCheckLoss(loss('2026-10-29T12:00:00Z'), now)).not.toBeNull();
    expect(recentCheckLoss(loss('2026-10-29T11:59:00Z'), now)).toBeNull();
  });
});
