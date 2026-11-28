import { describe, expect, it } from 'vitest';
import { withCount, withoutCount } from './tabTitle.ts';

describe('tab title', () => {
  it.each([
    ['Pulsix', 2, '(2) Pulsix'],
    ['Hosts · Pulsix', 12, '(12) Hosts · Pulsix'],
    ['(3) Inbox', 2, '(2) (3) Inbox'],
  ])('withCount(%j, %d) is %j', (title, n, want) => {
    expect(withCount(title, n)).toBe(want);
  });

  it.each([
    ['(3) Pulsix', 3, 'Pulsix'],
    ['(2) (3) Inbox', 2, '(3) Inbox'],
    // Only the prefix written for this count comes off.
    ['(3) Inbox', 2, '(3) Inbox'],
    ['Pulsix', 2, 'Pulsix'],
    ['Pulsix (3)', 3, 'Pulsix (3)'],
  ])('withoutCount(%j, %d) is %j', (title, n, want) => {
    expect(withoutCount(title, n)).toBe(want);
  });
});
