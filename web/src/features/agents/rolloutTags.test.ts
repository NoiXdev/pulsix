import { describe, expect, it } from 'vitest';
import { expiryFrom, parseTags } from './rolloutTags.ts';

describe('parseTags', () => {
  it('reads key=value pairs and leaves an empty field to the default', () => {
    expect(parseTags('')).toBeUndefined();
    expect(parseTags(' , ')).toBeUndefined();
    expect(parseTags('team=sales, rollout = q4')).toEqual([
      { key: 'team', value: 'sales' },
      { key: 'rollout', value: 'q4' },
    ]);
    expect(parseTags('team=')).toEqual([{ key: 'team', value: '' }]);
  });
  it('refuses a pair without a key or an equals sign', () => {
    expect(parseTags('team')).toBeNull();
    expect(parseTags('=x')).toBeNull();
  });
});

describe('expiryFrom', () => {
  it('adds whole days', () => {
    expect(expiryFrom(new Date('2026-11-30T12:00:00Z'), 30)).toBe('2026-12-30T12:00:00.000Z');
  });
});
