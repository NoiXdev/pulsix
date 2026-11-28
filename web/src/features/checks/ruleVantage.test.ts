import { describe, expect, it } from 'vitest';
import { en } from '../../i18n/en/index.ts';
import { de } from '../../i18n/de/index.ts';
import { ruleVantageText, vantageBody, vantageModeOf } from './ruleVantage.ts';

// Backlog 3.77: a rule on single probing points.
describe('ruleVantage', () => {
  it('reads a stored vantage back into the dialog’s choice', () => {
    expect(vantageModeOf(undefined)).toBe('all');
    expect(vantageModeOf('')).toBe('all');
    expect(vantageModeOf('manager')).toBe('manager');
    expect(vantageModeOf('0198f0a2-0000-7000-8000-000000000001')).toBe('agent');
  });

  it('writes per_vantage only for a per-vantage rule, with the vantage it names', () => {
    expect(vantageBody(false, 'manager', 'h1')).toEqual({});
    expect(vantageBody(true, 'all', 'h1')).toEqual({ per_vantage: true });
    expect(vantageBody(true, 'manager', 'h1')).toEqual({ per_vantage: true, vantage: 'manager' });
    expect(vantageBody(true, 'agent', 'h1')).toEqual({ per_vantage: true, vantage: 'h1' });
    expect(vantageBody(true, 'agent', '')).toEqual({ per_vantage: true });
  });

  it('says in the rules list which probing points a rule judges', () => {
    expect(ruleVantageText({ per_vantage: false }, en)).toBe('');
    expect(ruleVantageText({ per_vantage: true }, en)).toBe('each probing point');
    expect(ruleVantageText({ per_vantage: true, vantage: 'manager' }, de)).toBe('vom Pulsix-Server');
    expect(ruleVantageText({ per_vantage: true, vantage: '0198f0a2-0000-7000-8000-000000000001', vantage_name: 'probe-fra' }, en)).toBe('from probe-fra');
    expect(ruleVantageText({ per_vantage: true, vantage: '0198f0a2-0000-7000-8000-000000000001' }, en)).toBe('from 0198f0a2');
  });
});
