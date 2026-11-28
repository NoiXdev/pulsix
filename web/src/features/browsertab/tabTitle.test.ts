import { describe, expect, it } from 'vitest';
import { withCount, withoutCount } from './tabTitle.ts';

describe('tab title', () => {
  it.each([
    ['Pulsix', 2, '(2) Pulsix'],
    ['(2) Pulsix', 5, '(5) Pulsix'],
    ['(2) Pulsix', 0, 'Pulsix'],
    ['Hosts · Pulsix', 12, '(12) Hosts · Pulsix'],
  ])('withCount(%j, %d) is %j', (title, n, want) => {
    expect(withCount(title, n)).toBe(want);
  });

  it.each([
    ['(3) Pulsix', 'Pulsix'],
    ['Pulsix', 'Pulsix'],
    ['Pulsix (3)', 'Pulsix (3)'],
  ])('withoutCount(%j) is %j', (title, want) => {
    expect(withoutCount(title)).toBe(want);
  });
});
