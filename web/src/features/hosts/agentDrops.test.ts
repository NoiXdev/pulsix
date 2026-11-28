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

  it('names no loss dated ahead of this browser by more than an hour', () => {
    // The manager refuses a loss ahead of its own clock; one stored before
    // it did, or a browser clock behind, must not pin the note for ever.
    expect(recentCheckLoss(loss('2026-11-28T12:59:00Z'), now)).not.toBeNull();
    expect(recentCheckLoss(loss('2026-11-28T13:01:00Z'), now)).toBeNull();
    expect(recentCheckLoss(loss('2099-01-01T00:00:00Z'), now)).toBeNull();
  });
});
