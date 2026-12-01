import { describe, expect, it } from 'vitest';
import { impactTone, keepOnPages, statusTone, toggle } from './incidentsLogic.ts';

describe('incidentsLogic', () => {
  it('colours impact and status', () => {
    expect(impactTone('outage')).toBe('crit');
    expect(impactTone('degraded')).toBe('warn');
    expect(statusTone('resolved')).toBe('ok');
    expect(statusTone('monitoring')).toBe('accent');
  });

  it('toggles ids', () => {
    expect(toggle(['a'], 'b')).toEqual(['a', 'b']);
    expect(toggle(['a', 'b'], 'a')).toEqual(['b']);
  });

  it('keeps only components on the chosen pages', () => {
    const pageOf = new Map([
      ['c1', 'p1'],
      ['c2', 'p2'],
    ]);
    expect(keepOnPages(['c1', 'c2', 'c3'], ['p1'], pageOf)).toEqual(['c1', 'c3']);
  });
});
